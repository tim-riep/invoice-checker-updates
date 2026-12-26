// Package schema embeds the XML schemas of the check and release formats.
package schema

import _ "embed"

// Check is check.xsd.
//
//go:embed check.xsd
var Check string

// Applications is applications.xsd. It includes check.xsd.
//
//go:embed applications.xsd
var Applications string

// Syntaxes is syntaxes.xsd. It includes check.xsd.
//
//go:embed syntaxes.xsd
var Syntaxes string

// Countries is countries.xsd. It includes check.xsd.
//
//go:embed countries.xsd
var Countries string

// Release is release.xsd. It includes check.xsd.
//
//go:embed release.xsd
var Release string
