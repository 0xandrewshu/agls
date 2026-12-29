// Package external holds the release files that users fetch.
package external

import _ "embed" // for InstallScript

// InstallScript is the installer from the README. `update` runs the copy built
// into this binary, so it downloads release files but never a script.
//
//go:embed install.sh
var InstallScript string
