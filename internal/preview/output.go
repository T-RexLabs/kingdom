package preview

import (
	"bufio"
	"io"
	"os"
	"strings"
	"sync"
)

// outputTailLines bounds the output a preview keeps in memory for its status.
const (
	outputTailLines = 400
	maxOutputLine   = 4 << 10
)

// output keeps a server's recent lines, appends every line to its log and
// passes each to the preview as it comes.
type output struct {
	mu   sync.Mutex
	tail []string
	log  *os.File
}

func newOutput(log *os.File) *output { return &output{log: log} }

// copy reads lines from stream until it ends.
func (o *output) copy(stream io.Reader, line func(string)) {
	reader := bufio.NewReaderSize(stream, maxOutputLine)
	for {
		text, err := reader.ReadString('\n')
		if text != "" {
			text = strings.TrimRight(text, "\r\n")
			if len(text) > maxOutputLine {
				text = text[:maxOutputLine]
			}
			o.add(text)
			line(text)
		}
		if err != nil {
			return
		}
	}
}

func (o *output) add(line string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tail = append(o.tail, line)
	if extra := len(o.tail) - outputTailLines; extra > 0 {
		o.tail = append(o.tail[:0:0], o.tail[extra:]...)
	}
	if o.log != nil {
		_, _ = o.log.WriteString(line + "\n")
	}
}

func (o *output) lines() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.tail...)
}

func (o *output) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.log != nil {
		_ = o.log.Close()
		o.log = nil
	}
}
