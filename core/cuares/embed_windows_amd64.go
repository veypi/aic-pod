//go:build aic_desktop && windows && amd64

package cuares

import "embed"

//go:embed embed/windows-amd64
var Resources embed.FS
