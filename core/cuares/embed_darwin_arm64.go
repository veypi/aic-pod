//go:build aic_desktop && darwin && arm64

package cuares

import "embed"

//go:embed embed/darwin-arm64
var Resources embed.FS
