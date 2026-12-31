package processguardian

import (
	flatbuffers "github.com/google/flatbuffers/go"

	"kingdom/internal/processguardian/psecwire"
)

type windowsSandboxPolicy struct {
	writable []string
	readOnly []string
	denied   []string
	proxy    string
	peer     string
	// inbound admits connections from this host to the command's listeners.
	// ProcessContainer cannot limit them to one port.
	inbound bool
}

// Keep PSEC serialization portable so its wire format can be tested without
// a Windows host. The generated bindings carry the pinned schema layout.
func encodeWindowsSandboxPolicy(policy windowsSandboxPolicy) []byte {
	network := &psecwire.NetworkPolicyT{
		Ingress: &psecwire.IngressPolicyT{
			DefaultAction: psecwire.FilterActiondeny,
			HostLoopback:  psecwire.FilterActiondeny,
		},
	}
	spec := &psecwire.ProcessSecurityEnvironmentT{
		Version:                   &psecwire.SchemaVersionT{Major: 1, Minor: 1},
		DisallowWin32kSystemCalls: true,
		UiRestrictions:            0xff, // Eight basic Job Object UI restriction bits.
		FsReadWrite:               policy.writable,
		FsReadOnly:                policy.readOnly,
		FsDeny:                    policy.denied,
		NetworkPolicy:             network,
	}
	if policy.inbound {
		// An AppContainer accepts connections only with a server
		// capability. Untested on a Windows host.
		network.Ingress.HostLoopback = psecwire.FilterActionallow
		spec.Capabilities = "privateNetworkClientServer"
	}
	if policy.proxy != "" {
		spec.Capabilities = "privateNetworkClientServer"
		network.Proxy = &psecwire.ProxyInfoT{Url: policy.proxy}
		network.AllowedAppcontainerPeer = policy.peer
	} else {
		network.Egress = &psecwire.EndpointPolicyT{DefaultAction: psecwire.FilterActiondeny}
	}

	builder := flatbuffers.NewBuilder(1024)
	psecwire.FinishProcessSecurityEnvironmentBuffer(builder, spec.Pack(builder))
	return builder.FinishedBytes()
}
