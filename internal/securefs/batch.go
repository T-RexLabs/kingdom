package securefs

// durability is what a written file still needs before it survives a power
// loss: nothing, one FlushBatch, or rebuilding from its canonical content.
//
// Until FlushBatch has returned, a power loss may leave any file of a batch
// empty or partly written under its name, so nothing may count on the batch
// before then. FlushBatch covers the root's file system; the root is opened
// before the batch is written.
type durability int

const (
	durable durability = iota
	durableAfterFlush
	rebuildable
)
