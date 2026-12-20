// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import "regexp"

var (
	noSlashRE      = regexp.MustCompile(`^[^/]+$`)
	absolutePathRE = regexp.MustCompile(`^/`)
	// emailRE is deliberately loose: Google is the authority on addresses.
	emailRE     = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	lowercaseRE = regexp.MustCompile(`^[^A-Z]*$`)
	domainRE    = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,63}$`)
)
