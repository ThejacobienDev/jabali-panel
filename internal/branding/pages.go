// Package branding contains the Yaseir pages shared by the panel and agent.
package branding

import _ "embed"

// DomainDefaultIndex is the shipped domain default index page.
//go:embed domain_default_index.html
var DomainDefaultIndex string

// Error403 is the shipped error 403 page.
//go:embed error_403.html
var Error403 string

// Error404 is the shipped error 404 page.
//go:embed error_404.html
var Error404 string

// Error500 is the shipped error 500 page.
//go:embed error_500.html
var Error500 string

// DomainDisabled is the shipped domain disabled page.
//go:embed domain_disabled.html
var DomainDisabled string

// DomainUnconfigured is the shipped domain unconfigured page.
//go:embed domain_unconfigured.html
var DomainUnconfigured string
