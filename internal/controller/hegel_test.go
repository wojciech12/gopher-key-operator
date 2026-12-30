package controller

// Keeps the pinned Hegel module in go.mod: "go mod tidy", which CI runs, drops
// a requirement that no package imports.
import _ "hegel.dev/go/hegel"
