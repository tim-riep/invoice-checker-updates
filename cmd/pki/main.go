// Command pki makes the certificates and revocation lists that the releases
// are signed with. It runs on the computer of the maintainer only.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/term"

	"github.com/tim-riep/invoice-checker-updates/internal/pki"
)

const usage = `Usage: pki <command> --dir <directory outside of Git> [flags]

  root                                  make the root CA (10 years)
  intermediate [--name intermediate]    make an intermediate CA (3 years)
  signer --name <name>                  make a signing certificate (3 months)
         [--issuer intermediate]
  revoke --name <name>                  revoke a certificate
         [--issuer intermediate] [--reason keyCompromise]
  crl    [--issuer intermediate]        renew a revocation list
  key    --name <name>                  print a key without encryption, for
                                        the secret SIGNING_KEY; see
                                        docs/signing.md

Keys are encrypted with a passphrase. It is asked for, or read from
PKI_PASSPHRASE if that is set.
`

// reasons are those of RFC 5280, section 5.3.1.
var reasons = map[string]int{"unspecified": 0, "keyCompromise": 1, "caCompromise": 2, "superseded": 4, "cessationOfOperation": 5}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pki:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("no command")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("dir", "", "")
	name := fs.String("name", "", "")
	issuer := fs.String("issuer", "intermediate", "")
	reason := fs.String("reason", "keyCompromise", "")
	base := fs.String("crl-base", pki.DefaultCRLBase, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 || *dir == "" {
		fmt.Fprint(os.Stderr, usage)
		return errors.Join(errors.New("--dir is needed, further arguments are not"), err)
	}
	p := &pki.PKI{Dir: *dir, CRLBase: *base, Now: time.Now().UTC().Truncate(time.Second), Passphrase: passphrase}
	if err := p.Open(); err != nil {
		return err
	}
	switch args[0] {
	case "root":
		return p.Root()
	case "intermediate":
		if *name == "" {
			*name = "intermediate"
		}
		return p.Intermediate(*name)
	case "signer":
		return p.Signer(*name, *issuer)
	case "revoke":
		code, ok := reasons[*reason]
		if !ok {
			return fmt.Errorf("unknown reason %q", *reason)
		}
		return p.Revoke(*name, *issuer, code)
	case "crl":
		return p.CRL(*issuer)
	case "key":
		if term.IsTerminal(int(os.Stdout.Fd())) {
			return errors.New("will not print a private key to the terminal, see docs/signing.md")
		}
		key, err := p.Key(*name)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(key)
		return err
	}
	fmt.Fprint(os.Stderr, usage)
	return fmt.Errorf("unknown command %q", args[0])
}

func passphrase(name string, confirm bool) ([]byte, error) {
	if p := os.Getenv("PKI_PASSPHRASE"); p != "" {
		return []byte(p), nil
	}
	first, err := ask("Passphrase for " + name + ".key: ")
	if err != nil || !confirm {
		return first, err
	}
	second, err := ask("Repeat it: ")
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(first, second) {
		return nil, errors.New("the passphrases differ")
	}
	return first, nil
}

func ask(prompt string) ([]byte, error) {
	fmt.Fprint(os.Stderr, prompt)
	defer fmt.Fprintln(os.Stderr)
	return term.ReadPassword(int(os.Stdin.Fd()))
}
