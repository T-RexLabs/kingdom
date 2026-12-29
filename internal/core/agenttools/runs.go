package agenttools

// The run tools give the planner a look at the project's runs: a list of them
// and what each has to look at, and their stored screenshots. Kingdom runs them
// as reads, outside the workspace; the planner opens a run's pages with the
// page tools.
const (
	RunList = "run_list"
	// RunOpen opens a page of a run in the planner's browser page, which
	// the page tools then act on.
	RunOpen = "run_open"
	// ScreenshotView shows the planner's model a run's stored screenshot, so
	// only a model that accepts images is offered it.
	ScreenshotView = "screenshot_view"
)

var runTools = []Tool{
	{Name: RunList, Runner: Kingdom},
	{Name: RunOpen, Runner: Kingdom},
	{Name: ScreenshotView, Runner: Kingdom},
}

// IsRun reports whether name is one of the run tools.
func IsRun(name string) bool {
	for _, tool := range runTools {
		if tool.Name == name {
			return true
		}
	}
	return false
}
