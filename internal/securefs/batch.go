package securefs

// durability is what a written file still needs before it survives a power
// loss: nothing, one FlushBatch, or rebuilding from its canonical content.
type durability int

const (
	durable durability = iota
	durableAfterFlush
	rebuildable
)
