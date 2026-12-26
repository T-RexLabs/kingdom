package agenttools

// ShowcasePublish is the tool that publishes a self-contained page for people
// to view in Kingdom. Kingdom stores the page in the transaction that admits
// the call, and it never touches the workspace.
const ShowcasePublish = "showcase_publish"

var showcaseTools = []Tool{
	{Name: ShowcasePublish, Runner: Kingdom},
}
