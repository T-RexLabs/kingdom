package prompts

import (
	"fmt"
	"strings"
)

// maxListedHosts bounds the Allowed Hosts a prompt names; the rest are counted.
const maxListedHosts = 20

// InternetAccess is what an agent can reach on the web, as its run or planner
// chat allows: the level (off, limited or full), whether it has a browser
// and commands, and the Allowed Hosts. Kingdom computes it, so a run with a
// pinned catalog is still told its own access.
type InternetAccess struct {
	Level             string
	Browser, Commands bool
	AllowedHosts      []string
}

// text is the access section: what the agent can search and reach, in words
// for its own tools, and what a refusal looks like. An unknown level says
// nothing.
func (a InternetAccess) text() string {
	reach := a.reachers()
	hosts := a.listedHosts()
	var lines []string
	switch a.Level {
	case "full":
		line := "Internet Access is Full. You can search the web"
		if a.Browser {
			line += " and open any public web page in your browser"
		}
		if a.Commands {
			line += ", and your commands reach any public host"
		}
		lines = append(lines, line+".")
		if reach != "" {
			private := "This machine and private networks are reached only through Allowed Hosts"
			if hosts == "" {
				private += ", and there are none"
			} else {
				private += ": " + hosts
			}
			lines = append(lines, private+".")
		}
	case "limited":
		line := "Internet Access is Limited. You can search the web"
		switch {
		case reach == "":
		case hosts == "":
			line += ", but " + reach + " only the package registries; there are no Allowed Hosts"
		default:
			line += ", but " + reach + " only the package registries and the Allowed Hosts: " + hosts
		}
		lines = append(lines, line+".")
	case "off":
		line := "Internet Access is Off. You can't search the web"
		if reach != "" {
			line += ", and " + reach + " nothing outside Kingdom"
		}
		lines = append(lines, line+".")
	default:
		return ""
	}
	if reach == "" {
		return strings.Join(lines, "\n")
	}
	var refusal []string
	if a.Browser {
		refusal = append(refusal, "A page tool's result names any host Kingdom refused.")
	}
	if a.Commands {
		refusal = append(refusal, "A command's refused connection may only show as a failed connection.")
	}
	lines = append(lines, strings.Join(refusal, " ")+" Don't try to reach a refused host another way, and say so if the work needs it.")
	return strings.Join(lines, "\n")
}

// listedHosts names the Allowed Hosts, up to maxListedHosts, and counts the rest.
func (a InternetAccess) listedHosts() string {
	if len(a.AllowedHosts) <= maxListedHosts {
		return strings.Join(a.AllowedHosts, ", ")
	}
	return strings.Join(a.AllowedHosts[:maxListedHosts], ", ") + fmt.Sprintf(" and %d more", len(a.AllowedHosts)-maxListedHosts)
}

// reachers is the subject and verb for what reaches hosts: "your browser
// reaches", "your commands reach", both, or nothing.
func (a InternetAccess) reachers() string {
	switch {
	case a.Browser && a.Commands:
		return "your browser and commands reach"
	case a.Browser:
		return "your browser reaches"
	case a.Commands:
		return "your commands reach"
	}
	return ""
}
