package kanban

// ScreenshotQualityHint is advisory acquisition guidance, not an additional
// format, resolution or evidence gate. Preserve the actual original pixels.
const ScreenshotQualityHint = "Prefer lossless WebP for clear runtime screenshots (browser deviceScaleFactor 2, native capture at original resolution). PNG is fine if WebP is unavailable; use existing lossless conversion only. If oversized, crop irrelevant areas, not small text. Never repeatedly lossy-compress, downscale text, or substitute design images."

const ScreenshotQualityHintZH = "运行截图优先无损 WebP（浏览器 deviceScaleFactor=2，原生工具原分辨率），文字清晰；不支持可用 PNG 或已有的无损转码。超限先裁无关区域，不缩小细字、不反复有损压缩、不以设计稿替代实拍。"
