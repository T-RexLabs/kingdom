package processguardian

import (
	"slices"
	"testing"

	"kingdom/internal/processguardian/psecwire"
)

func TestWindowsSandboxPolicyEncoding(t *testing.T) {
	for _, mode := range []string{"offline", "brokered"} {
		t.Run(mode, func(t *testing.T) {
			policy := windowsSandboxPolicy{
				writable: []string{`C:\workspace`, `C:\scratch`},
				readOnly: []string{`C:\Windows\System32`},
				denied:   []string{`C:\`, `C:\workspace\.git`},
			}
			if mode == "brokered" {
				policy.proxy = "http://127.0.0.1:49222"
				policy.peer = "Kingdom.CLI_test"
			}

			encoded := encodeWindowsSandboxPolicy(policy)
			if !psecwire.ProcessSecurityEnvironmentBufferHasIdentifier(encoded) {
				t.Fatal("ProcessContainer policy lacks the PSEC identifier")
			}
			spec := psecwire.GetRootAsProcessSecurityEnvironment(encoded, 0).UnPack()
			if spec.Version == nil || spec.Version.Major != 1 || spec.Version.Minor != 1 {
				t.Fatalf("PSEC schema version = %+v, want 1.1", spec.Version)
			}
			if !spec.DisallowWin32kSystemCalls || spec.UiRestrictions != 0xff {
				t.Fatal("PSEC omitted the Windows UI restrictions")
			}
			if !slices.Equal(spec.FsReadWrite, policy.writable) || !slices.Equal(spec.FsReadOnly, policy.readOnly) ||
				!slices.Equal(spec.FsDeny, policy.denied) || len(spec.FsEnumerate) != 0 {
				t.Fatalf("PSEC encoded unexpected filesystem policy: %+v", spec)
			}
			network := spec.NetworkPolicy
			if network == nil || network.Ingress == nil || network.Ingress.DefaultAction != psecwire.FilterActiondeny ||
				network.Ingress.HostLoopback != psecwire.FilterActiondeny {
				t.Fatal("PSEC omitted the explicit deny-all ingress policy")
			}
			if mode == "brokered" {
				if network.Proxy == nil || network.Proxy.Url != policy.proxy || network.AllowedAppcontainerPeer != policy.peer ||
					network.Egress != nil || spec.Capabilities != "privateNetworkClientServer" {
					t.Fatalf("PSEC encoded unexpected brokered networking policy: %+v", network)
				}
				return
			}
			if network.Proxy != nil || network.AllowedAppcontainerPeer != "" || spec.Capabilities != "" ||
				network.Egress == nil || network.Egress.DefaultAction != psecwire.FilterActiondeny ||
				len(network.Egress.Allow) != 0 || len(network.Egress.Deny) != 0 {
				t.Fatalf("PSEC encoded unexpected offline networking policy: %+v", network)
			}
		})
	}
}

// A command with an inbound port takes connections from this host only.
func TestWindowsSandboxPolicyAdmitsHostConnectionsForAnInboundPort(t *testing.T) {
	encoded := encodeWindowsSandboxPolicy(windowsSandboxPolicy{writable: []string{`C:\scratch`}, readOnly: []string{`C:\workspace`}, inbound: true})
	spec := psecwire.GetRootAsProcessSecurityEnvironment(encoded, 0).UnPack()
	ingress := spec.NetworkPolicy.Ingress
	if ingress.HostLoopback != psecwire.FilterActionallow || ingress.DefaultAction != psecwire.FilterActiondeny {
		t.Fatalf("ingress %+v, want this host only", ingress)
	}
	if spec.Capabilities != "privateNetworkClientServer" || spec.NetworkPolicy.Egress == nil || spec.NetworkPolicy.Egress.DefaultAction != psecwire.FilterActiondeny {
		t.Fatalf("capabilities %q, egress %+v, want a server capability and no egress", spec.Capabilities, spec.NetworkPolicy.Egress)
	}
}
