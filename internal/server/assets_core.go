package server

import "embed"

// Core runtime assets. TypeScript sources, tsconfig files and migration notes
// remain build-time inputs and must not inflate the shipped binary.
//
// Optional trees (vendor/drawio, vendor/markdown-export, avatars/xiaomi-*,
// starmap) live in assets_optional.go behind the !lean tag. web/vendor and
// web/starmap must stay out of the core globs: they are separate directories
// precisely because go:embed has no exclusion syntax, and a recursive pattern
// would pull the optional trees back in and defeat the lean build.
//
//go:embed web/*.js web/*.css web/*.html web/*.svg web/settings-schema.json web/motorola-voip-guide.md
//go:embed web/locales/*.js web/themes
//go:embed web/vendor/*.js web/vendor/*.md web/vendor/*.txt
//go:embed web/vendor/docx-preview web/vendor/dxf-parser web/vendor/highlight.js web/vendor/mobile-capture web/vendor/pdfjs web/vendor/urdf-loader
//go:embed web/avatars/*.svg web/avatars/*.png
var assets embed.FS
