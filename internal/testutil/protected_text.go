package testutil

import (
	"regexp"
	"strings"
)

// domainWords are software terms that must not appear in Kingdom's protected
// prompt text, so roles can be retargeted to other kinds of work by editing
// guidance only. Workflow nouns (work order, plan, implementation, rework,
// files) and the runtime's own capabilities (reading files, running commands)
// are not domain words.
var domainWords = regexp.MustCompile(`(?i)\b(code|codes|tests?|testing|caches?|patch(?:es)?|compil(?:e|er|ation)|repositor(?:y|ies)|bugs?|refactor\w*|api|apis|software|debug\w*|deploy\w*|databases?|scripts?|commits?)\b`)

// ProtectedTextFindings reports software terms in protected prompt text and
// names of roles other than ownRoleID. The human Operator may be named. A
// role's last word ("advisor", "validator", "reviewer") is checked only when
// it differs from the owner's, since roles of one kind share it: so the UX
// Reviewer's text may say "reviewer" without naming the Reviewer role.
func ProtectedTextFindings(text string, roleIDs []string, ownRoleID string) []string {
	var findings []string
	for _, word := range domainWords.FindAllString(text, -1) {
		findings = append(findings, "domain word "+word)
	}
	ownWords := strings.Split(ownRoleID, "-")
	ownLast := ownWords[len(ownWords)-1]
	for _, roleID := range roleIDs {
		if roleID == ownRoleID || roleID == "operator" {
			continue
		}
		words := strings.Split(roleID, "-")
		last := words[len(words)-1]
		var names []string
		if len(words) > 1 || last != ownLast {
			names = append(names, strings.Join(words, "[ -]"))
		}
		if len(words) > 1 && last != ownLast {
			names = append(names, last)
		}
		for _, name := range names {
			if match := regexp.MustCompile(`(?i)\b` + name + `s?\b`).FindString(text); match != "" {
				findings = append(findings, "role "+roleID+" named as "+match)
			}
		}
	}
	return findings
}
