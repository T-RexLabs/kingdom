package planning

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"kingdom/internal/core/providerexecution"
)

type rexyEvidence struct {
	events   providerexecution.StagedContent
	messages providerexecution.StagedContent
	text     providerexecution.StagedContent
	release  func() error
}

func stageRexyEvidence(id string, reply rexyEvent, succeeded bool) (rexyEvidence, error) {
	dir, err := os.MkdirTemp("", "kingdom-rexy-evidence-")
	if err != nil {
		return rexyEvidence{}, err
	}
	release := func() error { return os.RemoveAll(dir) }
	evidence := rexyEvidence{release: release}
	if err := evidence.stage(dir, id, reply, succeeded); err != nil {
		_ = release()
		return rexyEvidence{}, err
	}
	return evidence, nil
}

func (e *rexyEvidence) stage(dir, id string, reply rexyEvent, succeeded bool) error {
	var events []rexyEvent
	if succeeded {
		events = append(events, reply)
	}
	raw, err := json.Marshal(events)
	if err != nil {
		return err
	}
	e.events, err = writeRexyEvidence(dir, id, "events.json", string(raw))
	if err != nil {
		return err
	}
	// The sidecar projects a single terminal reply; there is no remote message log.
	e.messages = e.events
	if succeeded {
		e.text, err = writeRexyEvidence(dir, id, "answer.txt", strings.TrimSpace(reply.Text))
	}
	return err
}

func writeRexyEvidence(dir, id, name, text string) (providerexecution.StagedContent, error) {
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		return providerexecution.StagedContent{}, err
	}
	return providerexecution.StagedContent{Path: path, Reference: providerexecution.ReferenceText(id, text)}, nil
}
