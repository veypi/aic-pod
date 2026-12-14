// Package providericons 是三方登录图标的本地资产（与 vbase 网页登录页同一份来源）：
// 微信 / 钉钉 / 飞书有本地图，其余提供商用 Font Awesome 品牌字体里的字形。
package providericons

import "embed"

//go:embed *.svg *.png
var Files embed.FS

// FABrands 是 Font Awesome 6 Brands Regular（SIL OFL 1.1），三方登录徽标用它的字形。
//
//go:embed fa-brands-400.ttf
var FABrands []byte
