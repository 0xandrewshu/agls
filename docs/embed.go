// Package docs holds the documents built into the binary.
package docs

import _ "embed" // for TraceRecipes

// TraceRecipes is both the doc and where `jq` gets its recipes: each
// `## "KEY", "ALIAS" - DESCRIPTION` section holds one, in its ```jq block. Those after
// the "# Addons" heading are addons. It is written for a reader who has only the
// installed binary.
//
//go:embed trace-recipes.md
var TraceRecipes string
