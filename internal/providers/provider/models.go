package provider

import "context"

// ModelSource lists the models available through a backend.
type ModelSource interface {
	Models(context.Context) ([]Model, error)
}

type Model struct {
	ID           string
	ProviderID   string
	ProviderName string
	Name         string
	Variants     []ModelVariant
}

// A variant ID is a backend selection, not necessarily a reasoning setting.
type ModelVariant struct {
	ID string `json:"id"`
}

// Managed combines the capabilities shared by a process-owned backend.
// Kingdom drains its consumers before closing it.
type Managed interface {
	Provider
	ModelSource
	Close() error
}
