package kugou

// 概念版 lite 的默认签名盐。
//
// 来源：MakcRe/KuGouMusicApi（MIT），commit 795b67b 的 util/helper.js；
// lite 身份取自同一 commit 的 util/config.json（liteAppid=3116、liteClientver=11440）。
// 代码注释只写来源，不复制上游其余硬编码 Cookie/会话/token。
//
// 这些常量只用于 concept/lite；标准版盐不同，不在此内嵌。
// 显式配置（Config.SignSalt 等非空值）优先于默认值；空字符串按“未设置”回落到这里。
// 全仓库只有本文件（及其测试）保存盐值，日志与文档不写盐值。
const (
	// DefaultSignSalt 是 lite android 网关签名盐（helper.js signatureAndroidParams
	// 的 lite 分支；signParamsKey 的 lite 分支同值）。
	DefaultSignSalt = "LnT6xpN3khm36zse0QzvmgTZ3waWdRSA"
	// DefaultWebSalt 是 web 签名盐（helper.js signatureWebParams）。
	DefaultWebSalt = "NVPh5oo715z5DIWAeQlhMDsWXXQV4hwt"
	// DefaultSignKeySalt 是 lite encryptKey=true 时 signKey 的盐（helper.js signKey 的 lite 分支）。
	DefaultSignKeySalt = "185672dd44712f60bb1736df5a377e82"
)
