package processguardian

// inboundAddressHolds has nothing to hold on Linux: the command's listeners
// are in its own network namespace, which only the guardian's relay reaches.
type inboundAddressHolds struct{}

func holdInboundAddresses(wireSpec) (*inboundAddressHolds, error) { return nil, nil }

func (*inboundAddressHolds) exposed() <-chan string { return nil }

func (*inboundAddressHolds) close() {}
