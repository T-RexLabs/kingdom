package showcase

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxTitleRunes bounds a title, which names the showcase in lists and cards.
	MaxTitleRunes = 120
	// MaxHTMLBytes bounds one version's page, well within the plugin gateway's
	// request size.
	MaxHTMLBytes = 2 << 20
)

// input is what an agent passes to showcase_publish.
type input struct {
	Title string `json:"title"`
	HTML  string `json:"html"`
}

// parseInput reads and checks a publish call's input. Its errors are written
// for the agent, which sees them as the tool's failure.
func parseInput(raw json.RawMessage) (input, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var in input
	if err := decoder.Decode(&in); err != nil {
		return input{}, fmt.Errorf("the showcase input must be an object with title and html: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return input{}, errors.New("the showcase input must be one JSON object")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || utf8.RuneCountInString(in.Title) > MaxTitleRunes {
		return input{}, fmt.Errorf("the showcase title must be 1 to %d characters", MaxTitleRunes)
	}
	if strings.ContainsFunc(in.Title, unicode.IsControl) {
		return input{}, errors.New("the showcase title must be one line of text")
	}
	if strings.TrimSpace(in.HTML) == "" {
		return input{}, errors.New("the showcase html is empty")
	}
	if len(in.HTML) > MaxHTMLBytes {
		return input{}, fmt.Errorf("the showcase html is %d bytes; a page holds at most %d", len(in.HTML), MaxHTMLBytes)
	}
	return in, nil
}
