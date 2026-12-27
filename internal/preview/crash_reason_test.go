package preview

import (
	"errors"
	"testing"

	"kingdom/internal/processguardian"
)

func TestCrashReasonSaysHowTheServerEnded(t *testing.T) {
	for want, crash := range map[string]struct {
		result      processguardian.Result
		waitErr     error
		notAnswered string
	}{
		"the server exited with status 1":                                                {result: processguardian.Result{ExitCode: 1}},
		"the server ended on signal 9":                                                   {result: processguardian.Result{ExitSignal: 9}},
		"the server did not answer in time":                                              {notAnswered: "the server did not answer in time"},
		"the server's guardian failed: lost":                                             {waitErr: errors.New("lost")},
		"the server exited with status 0 and left processes running, which were stopped": {result: processguardian.Result{FailureCode: processguardian.FailureDescendantLeak, FailureText: "provider leader exited while its process tree remained alive"}},
		"inbound port 4173 was taken on 192.168.1.2, outside loopback":                   {result: processguardian.Result{FailureCode: processguardian.FailureInboundPortExposed, FailureText: "inbound port 4173 was taken on 192.168.1.2, outside loopback"}},
	} {
		if got := crashReason(crash.result, crash.waitErr, crash.notAnswered); got != want {
			t.Errorf("crash reason %q, want %q", got, want)
		}
	}
}
