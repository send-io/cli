package tmpl

import (
	"regexp"
	"strings"
)

// SimpleTagRe is the simple engine's variable tag, {{name}} or {{{name}}}:
// the one rule the API's renderer and the template check both read.
var SimpleTagRe = regexp.MustCompile(`\{\{\{?\s*([A-Za-z0-9_]+)\s*\}?\}\}`)

// PersonalTag reports whether head is a per-contact merge tag ({{contact.x}},
// the unsubscribe URLs) that broadcast and automation personalization fill
// after the template renders, so a template need not declare it.
func PersonalTag(head string) bool {
	switch strings.ToLower(head) {
	case "contact", "unsubscribe_url", "resend_unsubscribe_url", "sendio_unsubscribe_url":
		return true
	}
	return false
}
