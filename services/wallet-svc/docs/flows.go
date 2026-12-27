package docs

import "embed"

// Flows holds the diagrams shown under the tags in Swagger UI.
//
//go:embed flows/*.svg
var Flows embed.FS
