package captures

import (
	"bytes"
	"testing"
)

// A capture is kept in pieces of at most a mebibyte, in order, so a full
// page of several megabytes fits the database's chunk rows.
func TestChunksSplitAtAMebibyteInOrder(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), chunkBytes/4)
	pieces := chunks(data)
	if len(pieces) != 3 || len(pieces[0]) != chunkBytes || len(pieces[1]) != chunkBytes {
		t.Fatalf("%d bytes became pieces of %d, %d and %d", len(data), len(pieces[0]), len(pieces[1]), len(pieces[2]))
	}
	if !bytes.Equal(bytes.Join(pieces, nil), data) {
		t.Fatal("the pieces do not join back")
	}
	if small := chunks([]byte("png")); len(small) != 1 || string(small[0]) != "png" {
		t.Fatalf("a small capture became %q", small)
	}
}
