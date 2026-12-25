package kanban

// ScreenshotQualityHint is advisory acquisition guidance, not an additional
// format, resolution or evidence gate. Preserve the actual original pixels.
const ScreenshotQualityHint = "Prefer lossless WebP for clear runtime screenshots (browser deviceScaleFactor 2, native capture at original resolution). PNG is fine if WebP is unavailable; use existing lossless conversion only. Keep a real target viewport (e.g. 1440×900/920); avoid arbitrary tall or full-page captures and blank space. Crop irrelevant areas when useful, preserving evidence and necessary context, even below the size limit. Never repeatedly lossy-compress, downscale text, or substitute design images."

const ScreenshotQualityHintZH = "运行截图优先无损 WebP（浏览器 deviceScaleFactor=2，原生工具原分辨率），文字清晰；不支持可用 PNG 或已有的无损转码。保持真实目标视口（如 1440×900/920），不随意拉高视口、截整页或留大量空白；按需裁无关区域，保留必要完整上下文与证据，不限于超限时。勿缩小细字、反复有损压缩或以设计稿替代实拍。"
