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
	"strings"
	"time"

	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

// FileRecord names where the file record of one folder Kingdom owns is kept:
// the run's own folder, never a throwaway copy. The zero FileRecord keeps none.
//
// The record is a cache, never an authority. For each regular file it holds
// the content Kingdom read or wrote there, with the file's identity at that
// moment. A file whose identity is still equal on every field, change time
// included, still holds that content: programs cannot set a change time, and
// every write, mode change, time change or replacement moves it. A file that
// changed in the same clock tick as it was observed would keep its identity, so
// such a file is never recorded (Git's "racy clean" rule). A missing, damaged or
// outdated record only means the files are read again.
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
// the next one, which replaces it only once the operation succeeds.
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

const fileRecordSchema = `CREATE TABLE files (path TEXT PRIMARY KEY, blob_id TEXT NOT NULL, mode_bits INTEGER NOT NULL,
device INTEGER NOT NULL, inode INTEGER NOT NULL, size_bytes INTEGER NOT NULL,
mtime_s INTEGER NOT NULL, mtime_ns INTEGER NOT NULL, ctime_s INTEGER NOT NULL, ctime_ns INTEGER NOT NULL) WITHOUT ROWID`

// openFileRecord returns nil for the zero record. A record that cannot be read
// is treated as empty.
func (s *Store) openFileRecord(ctx context.Context, record FileRecord, write bool) (_ *fileRecordSession, err error) {
	if record.path == "" {
		return nil, nil
	}
	session := &fileRecordSession{record: record}
	defer func() {
		if err != nil {
			session.Close()
		}
	}()
	if _, statErr := os.Stat(record.path); statErr == nil {
		if previous, openErr := openRecordDB(record.path, true); openErr == nil {
			lookup, prepareErr := previous.PrepareContext(ctx, `SELECT blob_id, mode_bits, device, inode, size_bytes, mtime_s, mtime_ns, ctime_s, ctime_ns FROM files WHERE path = ?`)
			if prepareErr == nil {
				session.previous, session.lookup = previous, lookup
			} else {
				_ = previous.Close()
			}
		}
	}
	if !write {
		return session, nil
	}
	if err := os.MkdirAll(filepath.Dir(record.path), 0o755); err != nil {
		return nil, fmt.Errorf("create file record folder: %w", err)
	}
	file, err := os.CreateTemp(filepath.Dir(record.path), ".files-*.record")
	if err != nil {
		return nil, fmt.Errorf("create file record: %w", err)
	}
	session.nextPath = file.Name()
	// The new file's time comes from the file system's own clock, which is the
	// clock that stamps the change times of the files observed after it.
	info, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil || closeErr != nil {
		return nil, fmt.Errorf("stamp file record: %w", errors.Join(statErr, closeErr))
	}
	modified := info.ModTime()
	session.observedFrom = securefs.FileIdentity{ChangeTimeSeconds: modified.Unix(), ChangeTimeNanoseconds: int64(modified.Nanosecond())}
	if session.next, err = openRecordDB(session.nextPath, false); err != nil {
		return nil, err
	}
	if _, err = session.next.ExecContext(ctx, fileRecordSchema); err != nil {
		return nil, fmt.Errorf("create file record: %w", err)
	}
	if session.nextTx, err = session.next.BeginTx(ctx, nil); err != nil {
		return nil, err
	}
	if session.insert, err = session.nextTx.PrepareContext(ctx, `INSERT OR REPLACE INTO files VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`); err != nil {
		return nil, err
	}
	return session, nil
}

func openRecordDB(path string, readOnly bool) (*sql.DB, error) {
	query := "_pragma=journal_mode(OFF)&_pragma=synchronous(OFF)&_pragma=cache_size(-1024)&_pragma=temp_store(FILE)"
	if readOnly {
		query = "mode=ro&_pragma=cache_size(-1024)"
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String())
	if err != nil {
		return nil, fmt.Errorf("open file record: %w", err)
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
func (r *fileRecordSession) note(ctx context.Context, path string, identity securefs.FileIdentity, blobID string, modeBits int64) error {
	if r == nil || r.insert == nil || identity.Inode == 0 && identity.Device == 0 {
		return nil
	}
	if identity.ChangeTimeSeconds > r.observedFrom.ChangeTimeSeconds ||
		identity.ChangeTimeSeconds == r.observedFrom.ChangeTimeSeconds && identity.ChangeTimeNanoseconds >= r.observedFrom.ChangeTimeNanoseconds {
		return nil // Racy: a change in this same tick would not show.
	}
	if _, err := r.insert.ExecContext(ctx, path, blobID, modeBits, identity.Device, identity.Inode, identity.SizeBytes, identity.ModTimeSeconds, identity.ModTimeNanoseconds, identity.ChangeTimeSeconds, identity.ChangeTimeNanoseconds); err != nil {
		return fmt.Errorf("record %q: %w", path, err)
	}
	return nil
}

// read returns the content of a tracked entry: from the record when its
// identity is the recorded one, else by reading it, which it then records.
func (r *fileRecordSession) read(ctx context.Context, entry trackedfs.TrackedEntry, path, entryType string) (string, trackedfs.Metadata, error) {
	if entryType == trackedfs.TypeFile && entry.Type == securefs.EntryTypeRegular {
		if file, ok := r.content(ctx, path, entry.Identity); ok {
			if err := r.note(ctx, path, entry.Identity, file.BlobID, file.ModeBits); err != nil {
				return "", trackedfs.Metadata{}, err
			}
			modified := entry.Identity.ModTimeSeconds*int64(time.Second) + entry.Identity.ModTimeNanoseconds
			return file.BlobID, trackedfs.Metadata{SizeBytes: entry.Identity.SizeBytes, ModeBits: file.ModeBits, ModifiedNS: modified}, nil
		}
	}
	blobID, metadata, identity, err := digestTracked(ctx, entry.Dir, entry.Name, path, entryType)
	if err != nil {
		return "", trackedfs.Metadata{}, err
	}
	if entryType == trackedfs.TypeFile {
		if err := r.note(ctx, path, identity, blobID, metadata.ModeBits); err != nil {
			return "", trackedfs.Metadata{}, err
		}
	}
	return blobID, metadata, nil
}

// commit replaces the folder's record with the one collected.
func (r *fileRecordSession) commit() error {
	if r == nil || r.next == nil {
		return nil
	}
	if err := r.insert.Close(); err != nil {
		return err
	}
	r.insert = nil
	if err := r.nextTx.Commit(); err != nil {
		return fmt.Errorf("commit file record: %w", err)
	}
	r.nextTx = nil
	if err := r.next.Close(); err != nil {
		return fmt.Errorf("close file record: %w", err)
	}
	r.next = nil
	// A record that is read after a crash must be whole: it is synced before it
	// takes the old one's place. Losing the rename only keeps the old record,
	// whose entries are still true.
	file, err := os.OpenFile(r.nextPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open file record: %w", err)
	}
	syncErr := file.Sync()
	if err := errors.Join(syncErr, file.Close()); err != nil {
		return fmt.Errorf("sync file record: %w", err)
	}
	r.closePrevious()
	if err := os.Rename(r.nextPath, r.record.path); err != nil {
		return fmt.Errorf("replace file record: %w", err)
	}
	r.nextPath = ""
	return nil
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

// Close drops what was not committed.
func (r *fileRecordSession) Close() {
	if r == nil {
		return
	}
	r.closePrevious()
	if r.insert != nil {
		_ = r.insert.Close()
	}
	if r.nextTx != nil {
		_ = r.nextTx.Rollback()
	}
	if r.next != nil {
		_ = r.next.Close()
	}
	if strings.TrimSpace(r.nextPath) != "" {
		_ = os.Remove(r.nextPath)
	}
}
