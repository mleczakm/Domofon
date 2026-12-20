package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Limits of attachments (see package files for the checks on the content).
const (
	MaxAttachments     = 3        // per message
	MaxAttachmentTotal = 10 << 20 // all files of a message
	MaxPendingPerUser  = 10       // uploaded and not yet used
	PendingTTL         = 24 * time.Hour
)

// ErrAttachment is a refusal to attach files; its text is shown to the person.
type ErrAttachment string

func (e ErrAttachment) Error() string { return string(e) }

// Attachment is a file of a message.
type Attachment struct {
	ID         int64
	TenantID   int64
	IssueID    int64
	EntryID    int64
	UploaderID int64
	Origin     string // upload, inbound
	State      string // pending, attached, skipped
	SkipReason string
	Name       string
	MIME       string
	Size       int64
	SHA256     string
	Key        string
	CreatedAt  time.Time
}

// Image reports whether the browser may show the file in the page.
func (a Attachment) Image() bool { return a.MIME == "image/jpeg" || a.MIME == "image/png" }

const attachmentCols = `id, tenant_id, COALESCE(issue_id, 0), COALESCE(entry_id, 0), COALESCE(uploader_id, 0), origin, state, skip_reason, name, mime, size, sha256, storage_key, created_at`

func scanAttachment(r interface{ Scan(...any) error }) (Attachment, error) {
	var a Attachment
	var at string
	err := r.Scan(&a.ID, &a.TenantID, &a.IssueID, &a.EntryID, &a.UploaderID, &a.Origin, &a.State, &a.SkipReason, &a.Name, &a.MIME, &a.Size, &a.SHA256, &a.Key, &at)
	a.CreatedAt = ParseTime(at)
	return a, err
}

func (s *Store) filesDir() string {
	if s.FilesDir != "" {
		return s.FilesDir
	}
	return "files"
}

func (s *Store) path(key string) (string, error) {
	if key == "" || strings.Contains(key, "..") || filepath.IsAbs(key) {
		return "", errors.New("bad storage key")
	}
	return filepath.Join(s.filesDir(), filepath.FromSlash(key)), nil
}

// writeFile stores bytes under a random name and returns the key and the checksum.
func (s *Store) writeFile(data []byte) (key, sum string, err error) {
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", "", err
	}
	name := hex.EncodeToString(rnd[:])
	key = name[:2] + "/" + name
	p, err := s.path(key)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return "", "", err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return "", "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	h := sha256.Sum256(data)
	return key, hex.EncodeToString(h[:]), nil
}

// SaveUpload keeps a cleaned file uploaded by a member until it is used in a message.
func (s *Store) SaveUpload(ctx context.Context, tenantID int64, uploader User, name, mime string, data []byte) (Attachment, error) {
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM attachments WHERE uploader_id = ? AND state = 'pending'`, uploader.ID).Scan(&n); err != nil {
		return Attachment{}, err
	}
	if n >= MaxPendingPerUser {
		return Attachment{}, ErrAttachment("Masz za dużo plików czekających na wysłanie. Wyślij wiadomość albo usuń niepotrzebne pliki.")
	}
	key, sum, err := s.writeFile(data)
	if err != nil {
		return Attachment{}, err
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO attachments (tenant_id, uploader_id, origin, state, name, mime, size, sha256, storage_key, created_at)
		VALUES (?, ?, 'upload', 'pending', ?, ?, ?, ?, ?, ?)`, tenantID, uploader.ID, name, mime, len(data), sum, key, s.ts())
	if err != nil {
		s.removeFile(key)
		return Attachment{}, err
	}
	id, _ := res.LastInsertId()
	return s.Attachment(ctx, tenantID, id)
}

// DeletePending removes a file that was uploaded and not used; only its uploader may do it.
func (s *Store) DeletePending(ctx context.Context, tenantID, id, userID int64) error {
	var key string
	err := s.DB.QueryRowContext(ctx, `DELETE FROM attachments WHERE id = ? AND tenant_id = ? AND uploader_id = ? AND state = 'pending' RETURNING storage_key`, id, tenantID, userID).Scan(&key)
	if err != nil {
		return notFound(err)
	}
	s.removeFile(key)
	return nil
}

func (s *Store) removeFile(key string) {
	if p, err := s.path(key); err == nil {
		_ = os.Remove(p)
	}
}

// Attachment loads one file of a community.
func (s *Store) Attachment(ctx context.Context, tenantID, id int64) (Attachment, error) {
	a, err := scanAttachment(s.DB.QueryRowContext(ctx, `SELECT `+attachmentCols+` FROM attachments WHERE id = ? AND tenant_id = ?`, id, tenantID))
	return a, notFound(err)
}

// Read returns the bytes of a stored file.
func (s *Store) ReadAttachment(a Attachment) ([]byte, error) {
	p, err := s.path(a.Key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// attachTx moves the uploader's pending files to a message. It refuses files that are not the person's
// own, were already used, belong to another community, or exceed the limits of a message.
func (s *Store) attachTx(ctx context.Context, tx *sql.Tx, tenantID, issueID, entryID, userID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > MaxAttachments {
		return ErrAttachment(fmt.Sprintf("Do jednej wiadomości możesz dołączyć najwyżej %d pliki.", MaxAttachments))
	}
	seen := map[int64]bool{}
	var total int64
	for _, id := range ids {
		if seen[id] {
			return ErrAttachment("Ten sam plik został dołączony dwa razy.")
		}
		seen[id] = true
		var size int64
		err := tx.QueryRowContext(ctx, `SELECT size FROM attachments WHERE id = ? AND tenant_id = ? AND uploader_id = ? AND state = 'pending'`, id, tenantID, userID).Scan(&size)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAttachment("Jeden z plików wygasł albo został już użyty. Dołącz go ponownie.")
		}
		if err != nil {
			return err
		}
		total += size
	}
	if total > MaxAttachmentTotal {
		return ErrAttachment("Pliki razem są za duże (najwyżej 10 MB w jednej wiadomości).")
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE attachments SET state = 'attached', issue_id = ?, entry_id = ? WHERE id = ?`, issueID, entryID, id); err != nil {
			return err
		}
	}
	return nil
}

// SaveInbound keeps (or records as skipped) a file that came with the manager's reply. Skipped files keep
// their name and the reason, so the page can say what did not make it.
func (s *Store) SaveInbound(ctx context.Context, tenantID, issueID, entryID int64, name, mime string, data []byte, skipReason string) error {
	state, key, sum := "attached", "", ""
	if skipReason != "" {
		state = "skipped"
	} else {
		var err error
		if key, sum, err = s.writeFile(data); err != nil {
			return err
		}
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO attachments (tenant_id, issue_id, entry_id, origin, state, skip_reason, name, mime, size, sha256, storage_key, created_at)
		VALUES (?, ?, ?, 'inbound', ?, ?, ?, ?, ?, ?, ?, ?)`, tenantID, issueID, entryID, state, skipReason, name, mime, len(data), sum, key, s.ts())
	if err != nil && key != "" {
		s.removeFile(key)
	}
	return err
}

// EntryAttachments lists the files of a message (and the skipped ones), oldest first.
func (s *Store) EntryAttachments(ctx context.Context, entryID int64) ([]Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+attachmentCols+` FROM attachments WHERE entry_id = ? ORDER BY id`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// issueAttachments groups the files of an issue by message.
func (s *Store) issueAttachments(ctx context.Context, tenantID, issueID int64) (map[int64][]Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+attachmentCols+` FROM attachments WHERE tenant_id = ? AND issue_id = ? AND entry_id IS NOT NULL ORDER BY id`, tenantID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out[a.EntryID] = append(out[a.EntryID], a)
	}
	return out, rows.Err()
}

// CleanupAttachments removes files that were uploaded and never used, rows whose message is gone, and files
// on disk that no row points to (left by a failed write or by a deleted issue). It returns how many files
// it removed.
func (s *Store) CleanupAttachments(ctx context.Context) (int, error) {
	removed := 0
	rows, err := s.DB.QueryContext(ctx, `DELETE FROM attachments WHERE state = 'pending' AND created_at < ? RETURNING storage_key`, Format(s.Now().Add(-PendingTTL)))
	if err != nil {
		return 0, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			_ = rows.Close()
			return 0, err
		}
		keys = append(keys, k)
	}
	_ = rows.Close()
	for _, k := range keys {
		s.removeFile(k)
		removed++
	}
	// files nobody points to; recent ones may belong to an upload that is being written
	used := map[string]bool{}
	krows, err := s.DB.QueryContext(ctx, `SELECT storage_key FROM attachments WHERE storage_key != ''`)
	if err != nil {
		return removed, err
	}
	for krows.Next() {
		var k string
		if err := krows.Scan(&k); err != nil {
			_ = krows.Close()
			return removed, err
		}
		used[k] = true
	}
	_ = krows.Close()
	root := s.filesDir()
	cutoff := s.Now().Add(-time.Hour)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil || used[filepath.ToSlash(rel)] {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil && info.ModTime().Before(cutoff) {
			if os.Remove(p) == nil {
				removed++
			}
		}
		return nil
	})
	return removed, nil
}

// MissingFiles lists attachments whose file is not in the files directory (for backup checks).
func (s *Store) MissingFiles(ctx context.Context) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, storage_key FROM attachments WHERE storage_key != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		var k string
		if err := rows.Scan(&id, &k); err != nil {
			return nil, err
		}
		p, err := s.path(k)
		if err != nil {
			out = append(out, id)
			continue
		}
		if _, err := os.Stat(p); err != nil {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// BackupFiles copies the files that rows point to into dir, keeping their keys, so that a database copy
// and its files can be restored together.
func (s *Store) BackupFiles(ctx context.Context, dir string) (int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT storage_key FROM attachments WHERE storage_key != ''`)
	if err != nil {
		return 0, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			_ = rows.Close()
			return 0, err
		}
		keys = append(keys, k)
	}
	_ = rows.Close()
	// cover photos of communities are files too
	covers, err := s.DB.QueryContext(ctx, `SELECT id, cover_version FROM tenants WHERE cover_version > 0`)
	if err != nil {
		return 0, err
	}
	for covers.Next() {
		var id, v int64
		if err := covers.Scan(&id, &v); err != nil {
			_ = covers.Close()
			return 0, err
		}
		keys = append(keys, CoverKey(id, v, "large"), CoverKey(id, v, "small"))
	}
	_ = covers.Close()
	n := 0
	for _, k := range keys {
		src, err := s.path(k)
		if err != nil {
			return n, err
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return n, fmt.Errorf("attachment file %s: %w", k, err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(k))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return n, err
		}
		if err := os.WriteFile(dst, data, 0o640); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// AttachmentFor returns a file the viewer may open: a file of an issue the viewer may see (the same rule as
// the list: the community's issues and the viewer's own private ones), or the viewer's own pending upload.
// Administrators get no extra access to private issues. private tells whether the issue is private.
func (s *Store) AttachmentFor(ctx context.Context, tenantID, id, viewerID int64) (a Attachment, private bool, err error) {
	a, err = s.Attachment(ctx, tenantID, id)
	if err != nil {
		return Attachment{}, false, err
	}
	if a.State == "pending" {
		if a.UploaderID != viewerID {
			return Attachment{}, false, ErrNotFound
		}
		return a, true, nil
	}
	if a.State != "attached" || a.IssueID == 0 {
		return Attachment{}, false, ErrNotFound
	}
	var vis string
	err = s.DB.QueryRowContext(ctx, `SELECT i.visibility FROM issues i WHERE i.id = ? AND i.tenant_id = ?`+visible,
		a.IssueID, tenantID, viewerID).Scan(&vis)
	if err != nil {
		return Attachment{}, false, notFound(err)
	}
	return a, vis == "private", nil
}
