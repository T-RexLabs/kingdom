package api

import (
	"context"
	"time"

	gen "kingdom/internal/apigen"
	"kingdom/internal/providers/provider"
)

// NewFixedProviderModelCatalog projects configured models without starting a
// provider process or checking remote account entitlements.
func NewFixedProviderModelCatalog(models []provider.Model) ProviderModelCatalog {
	return &fixedProviderModelCatalog{
		items:    providerModels(models),
		loadedAt: time.Now().UTC(),
	}
}

type fixedProviderModelCatalog struct {
	items    []gen.ProviderModel
	loadedAt time.Time
}

func (c *fixedProviderModelCatalog) Snapshot(ctx context.Context, _ bool) (ProviderModelCatalogSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return ProviderModelCatalogSnapshot{}, err
	}
	loadedAt := c.loadedAt
	return ProviderModelCatalogSnapshot{
		Items:         cloneProviderModels(c.items),
		Status:        ProviderModelCatalogStatusFresh,
		LastSuccessAt: &loadedAt,
	}, nil
}

func (c *fixedProviderModelCatalog) List(ctx context.Context, refresh bool) ([]gen.ProviderModel, error) {
	snapshot, err := c.Snapshot(ctx, refresh)
	return snapshot.Items, err
}
