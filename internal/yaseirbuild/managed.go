//go:build !jabali_upstream

// Package yaseirbuild distinguishes Yaseir-managed builds from upstream builds.
package yaseirbuild

// Managed is true by default in the Yaseir integration branch. Upstream-only
// compatibility tests must explicitly opt out using the jabali_upstream tag.
const Managed = true
