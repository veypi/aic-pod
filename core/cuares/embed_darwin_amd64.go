//go:build aic_desktop && darwin && amd64

package cuares

import "embed"

//go:embed embed/darwin-amd64
var Resources embed.FS
