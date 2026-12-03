package executor

import "testing"

func TestEmitterWithoutCallback(t *testing.T) {
	for _, emitter := range []*Emitter{nil, {}, NewEmitter(nil)} {
		emitter.Log("job", "output", "stdout")
		emitter.Done("job", 0)
		emitter.Status("job", "stopped")
	}
}
