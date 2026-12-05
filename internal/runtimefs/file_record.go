package runtimefs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

// FileRecord names where the file record of one folder Kingdom owns is kept:
// the run's own folder, never a throwaway copy. The zero FileRecord keeps none.
//
// The record is a cache, never an authority, and failing to read or write it
// only means files are read again. For each regular file it holds the content
// Kingdom read or wrote there, with the file's identity at that moment. A file
// whose identity is still equal on every field, change time included, still
// holds that content: on the macOS and Linux file systems that keep change
// times (securefs.Root.KeepsChangeTimes) no program can set one, and every
// change by a program moves it. The record is used only while no program of the
// run is running, as restore, capture and change counting already require.
// Elsewhere, Windows included, no record is kept. A file whose change time is
// not older than a stamp taken on the folder's own file system before the walk
// is never recorded, because a later change in the same tick would not show
// (Git's "racy clean" rule). A record from another boot is ignored, because a
// power loss can keep a file's identity without its data.
type FileRecord struct {
	path string
}

// RunFolderRecord is the record of the run's own folder, beside the run's
// target and never inside the folder it describes.
func (s *Store) RunFolderRecord(runID string) FileRecord {
	return FileRecord{path: filepath.Join(filepath.Dir(s.RunTargetRoot(runID)), "files.record")}
}

// RemoveFileRecord forgets a folder's record, for when the folder is replaced.
func (s *Store) RemoveFileRecord(record FileRecord) error {
	if record.path == "" {
		return nil
	}
	if err := os.Remove(record.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove file record: %w", err)
	}
	return nil
}

type recordedFile struct {
	BlobID   string
	ModeBits int64
}

// fileRecordSession reads a folder's last record and, when writing, collects
// the next one, which replaces it only once the operation succeeds. A nil
// session keeps no record.
type fileRecordSession struct {
	record       FileRecord
	previous     *sql.DB
	lookup       *sql.Stmt
	next         *sql.DB
	nextTx       *sql.Tx
	insert       *sql.Stmt
	nextPath     string
	observedFrom securefs.FileIdentity
}

const fileRecordSchema = `CREATE TABLE boot (id TEXT NOT NULL);
CREATE TABLE files (path TEXT PRIMARY KEY, blob_id TEXT NOT NULL, mode_bits INTEGER NOT NULL,
device INTEGER NOT NULL, inode INTEGER NOT NULL, size_bytes INTEGER NOT NULL,
mtime_s INTEGER NOT NULL, mtime_ns INTEGER NOT NULL, ctime_s INTEGER NOT NULL, ctime_ns INTEGER NOT NULL) WITHOUT ROWID`

const fileRecordTempPattern = ".files-*.record"

// openFileRecord opens the record of the folder pinned by folder. To write the
// next record it stamps the folder first, so nothing observed in it is older
// than the stamp unless it changed before. It returns nil when the record
// cannot be used at all.
func openFileRecord(ctx context.Context, record FileRecord, folder *securefs.Root, write bool) *fileRecordSession {
	boot, ok := currentBoot()
	if record.path == "" || !ok || !folder.KeepsChangeTimes() {
		return nil
	}
	session := &fileRecordSession{record: record}
	session.openPrevious(ctx, boot)
	if write && !session.startNext(ctx, folder, boot) {
		session.dropNext()
	}
	return session
}

func (r *fileRecordSession) openPrevious(ctx context.Context, boot string) {
	if _, err := os.Stat(r.record.path); err != nil {
		return
	}
	previous, err := openRecordDB(r.record.path, true)
	if err != nil {
		return
	}
	var recordedBoot string
	if err := previous.QueryRowContext(ctx, `SELECT id FROM boot`).Scan(&recordedBoot); err != nil || recordedBoot != boot {
		_ = previous.Close()
		return
	}
	lookup, err := previous.PrepareContext(ctx, `SELECT blob_id, mode_bits, device, inode, size_bytes, mtime_s, mtime_ns, ctime_s, ctime_ns FROM files WHERE path = ?`)
	if err != nil {
		_ = previous.Close()
		return
	}
	r.previous, r.lookup = previous, lookup
}

func (r *fileRecordSession) startNext(ctx context.Context, folder *securefs.Root, boot string) bool {
	dir := filepath.Dir(r.record.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	// Left by an operation that was killed; operations on one folder never
	// overlap.
	if stale, err := filepath.Glob(filepath.Join(dir, fileRecordTempPattern)); err == nil {
		for _, path := range stale {
			_ = os.Remove(path)
		}
	}
	stamp, err := folder.TouchIdentity()
	if err != nil {
		return false
	}
	r.observedFrom = stamp
	file, err := os.CreateTemp(dir, fileRecordTempPattern)
	if err != nil {
		return false
	}
	r.nextPath = file.Name()
	if err := file.Close(); err != nil {
		return false
	}
	if r.next, err = openRecordDB(r.nextPath, false); err != nil {
		return false
	}
	if _, err := r.next.ExecContext(ctx, fileRecordSchema); err != nil {
		return false
	}
	if _, err := r.next.ExecContext(ctx, `INSERT INTO boot VALUES (?)`, boot); err != nil {
		return false
	}
	if r.nextTx, err = r.next.BeginTx(ctx, nil); err != nil {
		return false
	}
	r.insert, err = r.nextTx.PrepareContext(ctx, `INSERT OR REPLACE INTO files VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	return err == nil
}

func openRecordDB(path string, readOnly bool) (*sql.DB, error) {
	query := "_pragma=journal_mode(OFF)&_pragma=synchronous(OFF)&_pragma=cache_size(-1024)&_pragma=temp_store(FILE)"
	if readOnly {
		query = "mode=ro&_pragma=cache_size(-1024)"
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// content returns what the record says a file holds, if its identity is still
// the recorded one.
func (r *fileRecordSession) content(ctx context.Context, path string, identity securefs.FileIdentity) (recordedFile, bool) {
	if r == nil || r.lookup == nil {
		return recordedFile{}, false
	}
	var file recordedFile
	var recorded securefs.FileIdentity
	if err := r.lookup.QueryRowContext(ctx, path).Scan(&file.BlobID, &file.ModeBits, &recorded.Device, &recorded.Inode, &recorded.SizeBytes, &recorded.ModTimeSeconds, &recorded.ModTimeNanoseconds, &recorded.ChangeTimeSeconds, &recorded.ChangeTimeNanoseconds); err != nil {
		return recordedFile{}, false
	}
	identity.ContentSHA256 = ""
	if recorded != identity {
		return recordedFile{}, false
	}
	return file, true
}

// note records that the file with this identity holds blobID. The identity
// must be the one observed while its content was read or confirmed.
func (r *fileRecordSession) note(ctx context.Context, path string, identity securefs.FileIdentity, blobID string, modeBits int64) {
	if r == nil || r.insert == nil {
		return
	}
	if identity.ChangeTimeSeconds > r.observedFrom.ChangeTimeSeconds ||
		identity.ChangeTimeSeconds == r.observedFrom.ChangeTimeSeconds && identity.ChangeTimeNanoseconds >= r.observedFrom.ChangeTimeNanoseconds {
		return // Racy: a change in this same tick would not show.
	}
	if _, err := r.insert.ExecContext(ctx, path, blobID, modeBits, identity.Device, identity.Inode, identity.SizeBytes, identity.ModTimeSeconds, identity.ModTimeNanoseconds, identity.ChangeTimeSeconds, identity.ChangeTimeNanoseconds); err != nil {
		r.dropNext()
	}
}

// readTracked returns the content of a tracked entry: from the record when its
// identity is the recorded one, else by reading it, which it then records.
func (s *Store) readTracked(ctx context.Context, files *fileRecordSession, entry trackedfs.TrackedEntry, path, entryType string) (string, trackedfs.Metadata, error) {
	if entryType == trackedfs.TypeFile && entry.Type == securefs.EntryTypeRegular {
		if file, ok := files.content(ctx, path, entry.Identity); ok {
			files.note(ctx, path, entry.Identity, file.BlobID, file.ModeBits)
			modified := entry.Identity.ModTimeSeconds*int64(time.Second) + entry.Identity.ModTimeNanoseconds
			return file.BlobID, trackedfs.Metadata{SizeBytes: entry.Identity.SizeBytes, ModeBits: file.ModeBits, ModifiedNS: modified}, nil
		}
	}
	blobID, metadata, identity, err := s.digest(ctx, entry.Dir, entry.Name, path, entryType)
	if err != nil {
		return "", trackedfs.Metadata{}, err
	}
	if entryType == trackedfs.TypeFile {
		files.note(ctx, path, identity, blobID, metadata.ModeBits)
	}
	return blobID, metadata, nil
}

// commit replaces the folder's record with the one collected, or keeps the
// last one if that fails.
func (r *fileRecordSession) commit() {
	if r == nil || r.next == nil {
		return
	}
	defer r.dropNext()
	if err := r.insert.Close(); err != nil {
		return
	}
	r.insert = nil
	if err := r.nextTx.Commit(); err != nil {
		return
	}
	r.nextTx = nil
	if err := r.next.Close(); err != nil {
		return
	}
	r.next = nil
	// A record that is read after a crash must be whole, so it is synced before
	// it takes the old one's place. Losing the rename only keeps the old record,
	// whose entries are still true.
	file, err := os.OpenFile(r.nextPath, os.O_RDWR, 0)
	if err != nil {
		return
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return
	}
	r.closePrevious()
	if err := os.Rename(r.nextPath, r.record.path); err == nil {
		r.nextPath = ""
	}
}

func (r *fileRecordSession) closePrevious() {
	if r.lookup != nil {
		_ = r.lookup.Close()
		r.lookup = nil
	}
	if r.previous != nil {
		_ = r.previous.Close()
		r.previous = nil
	}
}

// dropNext stops collecting the next record and removes what was collected.
func (r *fileRecordSession) dropNext() {
	if r.insert != nil {
		_ = r.insert.Close()
		r.insert = nil
	}
	if r.nextTx != nil {
		_ = r.nextTx.Rollback()
		r.nextTx = nil
	}
	if r.next != nil {
		_ = r.next.Close()
		r.next = nil
	}
	if r.nextPath != "" {
		_ = os.Remove(r.nextPath)
		r.nextPath = ""
	}
}

// Close drops what was not committed.
func (r *fileRecordSession) Close() {
	if r == nil {
		return
	}
	r.closePrevious()
	r.dropNext()
}
