package orchestration

import "time"

// providerExecutionLeaseDuration covers the provider request's silence limit
// and its complete quiet cancellation path. The lease heartbeat renews it for
// as long as the request runs, so a request has no total duration limit.
func (o *orchestrationLoop) providerExecutionLeaseDuration() time.Duration {
	var leaseDuration time.Duration
	for _, allowance := range []time.Duration{o.streamInactivity, o.cancelGrace, o.cancelForce} {
		if allowance > 0 {
			leaseDuration += allowance
		}
	}
	return leaseDuration
}
