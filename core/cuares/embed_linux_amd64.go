//go:build aic_desktop && linux && amd64

package cuares

import "embed"

//go:embed embed/linux-amd64
var Resources embed.FS
