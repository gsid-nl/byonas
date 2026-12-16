// Package packaging holds what the package and the programs in it share.
package packaging

import _ "embed"

// ReleaseKey is the public half of the key the releases are signed with;
// scripts/release-key.sh made it.
//
//go:embed release-key.asc
var ReleaseKey []byte
