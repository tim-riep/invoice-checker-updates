package pki

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"io"
)

// Keys are stored as encrypted PKCS#8 (RFC 5958, RFC 8018): PBES2 with PBKDF2,
// HMAC-SHA-256 and AES-256-CBC, which OpenSSL reads too. The standard library
// has the algorithms, but not the format.

const (
	iterations    = 600_000
	maxIterations = 10_000_000
	minPassphrase = 12
	keySize       = 32
)

var (
	oidPBES2      = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidHMACSHA256 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidAES256CBC  = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
)

type encryptedKeyInfo struct {
	Algorithm struct {
		OID    asn1.ObjectIdentifier
		Params pbes2Params
	}
	Data []byte
}

type pbes2Params struct {
	KDF struct {
		OID    asn1.ObjectIdentifier
		Params pbkdf2Params
	}
	Cipher struct {
		OID asn1.ObjectIdentifier
		IV  []byte
	}
}

type pbkdf2Params struct {
	Salt       []byte
	Iterations int
	KeyLength  int `asn1:"optional"`
	PRF        pkix.AlgorithmIdentifier
}

func encryptKey(key *ecdsa.PrivateKey, passphrase []byte, random io.Reader) ([]byte, error) {
	if len(passphrase) < minPassphrase {
		return nil, errors.New("the passphrase needs at least 12 characters")
	}
	plain, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	seed := make([]byte, 16+aes.BlockSize)
	if _, err := io.ReadFull(random, seed); err != nil {
		return nil, err
	}
	var info encryptedKeyInfo
	info.Algorithm.OID = oidPBES2
	params := &info.Algorithm.Params
	params.KDF.OID = oidPBKDF2
	params.KDF.Params = pbkdf2Params{
		Salt: seed[:16], Iterations: iterations,
		PRF: pkix.AlgorithmIdentifier{Algorithm: oidHMACSHA256, Parameters: asn1.NullRawValue},
	}
	params.Cipher.OID, params.Cipher.IV = oidAES256CBC, seed[16:]
	block, err := derive(passphrase, params.KDF.Params)
	if err != nil {
		return nil, err
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	info.Data = append(plain, bytes.Repeat([]byte{byte(padding)}, padding)...)
	cipher.NewCBCEncrypter(block, params.Cipher.IV).CryptBlocks(info.Data, info.Data)
	der, err := asn1.Marshal(info)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: der}), nil
}

func decryptKey(data, passphrase []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "ENCRYPTED PRIVATE KEY" {
		return nil, errors.New("not an encrypted PKCS#8 key")
	}
	var info encryptedKeyInfo
	if rest, err := asn1.Unmarshal(block.Bytes, &info); err != nil || len(rest) > 0 {
		return nil, errors.New("unknown form of encryption")
	}
	params := info.Algorithm.Params
	kdf := params.KDF.Params
	if !info.Algorithm.OID.Equal(oidPBES2) || !params.KDF.OID.Equal(oidPBKDF2) ||
		!kdf.PRF.Algorithm.Equal(oidHMACSHA256) || !params.Cipher.OID.Equal(oidAES256CBC) ||
		kdf.Iterations < 1 || kdf.Iterations > maxIterations ||
		len(params.Cipher.IV) != aes.BlockSize || len(info.Data) == 0 || len(info.Data)%aes.BlockSize != 0 {
		return nil, errors.New("unknown form of encryption")
	}
	aesBlock, err := derive(passphrase, kdf)
	if err != nil {
		return nil, err
	}
	cipher.NewCBCDecrypter(aesBlock, params.Cipher.IV).CryptBlocks(info.Data, info.Data)
	wrong := errors.New("wrong passphrase")
	padding := int(info.Data[len(info.Data)-1])
	if padding < 1 || padding > aes.BlockSize {
		return nil, wrong
	}
	key, err := x509.ParsePKCS8PrivateKey(info.Data[:len(info.Data)-padding])
	if err != nil {
		return nil, wrong
	}
	if k, ok := key.(*ecdsa.PrivateKey); ok {
		return k, nil
	}
	return nil, errors.New("not an ECDSA key")
}

func derive(passphrase []byte, p pbkdf2Params) (cipher.Block, error) {
	key, err := pbkdf2.Key(sha256.New, string(passphrase), p.Salt, p.Iterations, keySize)
	if err != nil {
		return nil, err
	}
	return aes.NewCipher(key)
}
