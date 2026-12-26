// Package schema embeds the XML schemas of the check and release formats.
package schema

import _ "embed"

// Check is check.xsd.
//
//go:embed check.xsd
var Check string

// Release is release.xsd. It includes check.xsd.
//
//go:embed release.xsd
var Release string
