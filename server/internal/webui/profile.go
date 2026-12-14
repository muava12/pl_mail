// Settings → Profile (#159): the name, the picture and the saved handwritten
// signature.
//
// The reference draws three cards here (templates/settings/_profile.html.twig):
// the name and picture form, the Libravatar switch, and the handwritten
// signature. The switch is drawn only where the installation serves Libravatar,
// which this port does not, so the two cards the reference always shows are the
// two this screen has. The field names and their order are the reference's form
// (src/Form/User/ProfileType.php): nameFirst, nameLast, then the picture.
//
// Two pictures live on the "user" row as filenames (avatar, signature, both
// varchar(255) in the frozen schema) and the bytes live under the blob
// directory, exactly as the reference keeps them under var/uploads. Neither
// filename is in the address the browser asks for: the picture is served from
// one fixed route that answers whoever the session names, which is the scoping
// the reference gets from its random filename and its own-user check.
package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/blob"
)

const (
	// avatarMaxBytes and signatureMaxBytes are the reference's ceilings
	// (AvatarStorage::MAX_BYTES, SignatureStorage::MAX_BYTES). A picture is a
	// face; a signature is a trimmed scribble, and a megabyte is already an
	// uploaded scan rather than the pad's few kilobytes.
	avatarMaxBytes    = 4 << 20
	signatureMaxBytes = 1 << 20

	// nameLimit is what the two name columns hold: varchar(255).
	nameLimit = 255

	// avatarColumn and signatureColumn are the two file columns. They are named
	// here so savePicture can refuse anything else: the column goes into the
	// statement, and a caller that passes a string from a request would be
	// writing SQL.
	avatarColumn    = "avatar"
	signatureColumn = "signature"
)

// Image types a picture may be: the reference's list (AvatarStorage::ALLOWED_MIME).
// The signature is PNG only, because it is stamped onto somebody else's
// document and has to carry a transparent background.
var (
	avatarTypes    = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}
	signatureTypes = map[string]bool{"image/png": true}
)

// Profile serves the screen's routes. Store is the "user" row, Pictures the
// directory the two files are written to, Sessions the cookie they arrive with.
type Profile struct {
	Store    Source
	Pictures *blob.Store
	Sessions *auth.Sessions
}

// ProfileSettings is what the screen reads. The two file columns travel as
// booleans: the browser never needs the filename, because the picture is served
// from a fixed address.
type ProfileSettings struct {
	NameFirst    string `json:"nameFirst"`
	NameLast     string `json:"nameLast"`
	HasAvatar    bool   `json:"hasAvatar"`
	HasSignature bool   `json:"hasSignature"`
}

// ProfileRow is one row as this screen reads it: the two names, the two file
// columns, and the password hash the session cookie is checked against.
type ProfileRow struct {
	ProfileSettings
	AvatarFile    string
	SignatureFile string
	Password      string
}

// Register puts the screen's routes on the server's mux, beside the other
// settings routes: the same session cookie, and the same rule that the person
// comes from the session and never from a parameter.
func (p *Profile) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/profile", p.read)
	mux.HandleFunc("POST /api/profile", p.save)
	mux.HandleFunc("GET /api/profile/avatar", p.avatar)
	mux.HandleFunc("GET /api/profile/signature", p.signature)
	mux.HandleFunc("POST /api/profile/signature", p.saveSignature)
	mux.HandleFunc("DELETE /api/profile/signature", p.clearSignature)
}

// LoadProfile reads one user's row. It is a COALESCE rather than three nullable
// scans: a row with no picture and a row that has one are the same statement,
// and the empty string is what "none" means everywhere below.
func LoadProfile(ctx context.Context, src Source, userID int32) (ProfileRow, error) {
	var row ProfileRow
	err := src.QueryRow(ctx, `
		SELECT name_first, name_last, COALESCE(avatar, ''), COALESCE(signature, ''), password
		FROM "user" WHERE id = $1 AND deleted_at IS NULL`, userID).
		Scan(&row.NameFirst, &row.NameLast, &row.AvatarFile, &row.SignatureFile, &row.Password)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProfileRow{}, ErrNoUser
	}
	if err != nil {
		return ProfileRow{}, fmt.Errorf("load profile: %w", err)
	}
	row.HasAvatar = row.AvatarFile != ""
	row.HasSignature = row.SignatureFile != ""
	return row, nil
}

// SaveName writes the two name columns. Both are NOT NULL in the schema, so the
// caller refuses an empty name before it gets here.
func SaveName(ctx context.Context, src Source, userID int32, first, last string) error {
	tag, err := src.Exec(ctx, `
		UPDATE "user" SET name_first = $2, name_last = $3, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL`, userID, first, last)
	if err != nil {
		return fmt.Errorf("save name: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoUser
	}
	return nil
}

// savePicture points one of the two file columns at a file, or at nothing when
// file is empty. NULLIF turns the empty string into the NULL the schema stores.
func savePicture(ctx context.Context, src Source, userID int32, column, file string) error {
	if column != avatarColumn && column != signatureColumn {
		return fmt.Errorf("save picture: no column named %q", column)
	}
	tag, err := src.Exec(ctx, `
		UPDATE "user" SET `+column+` = NULLIF($2, ''), updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL`, userID, file)
	if err != nil {
		return fmt.Errorf("save %s: %w", column, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoUser
	}
	return nil
}

// read answers the two names and whether either picture is set.
func (p *Profile) read(w http.ResponseWriter, r *http.Request) {
	_, row, ok := p.person(w, r)
	if !ok {
		return
	}
	writeProfileJSON(w, http.StatusOK, row.ProfileSettings)
}

// save writes the name, and the picture when the form carried one. One request
// for both, because the reference's form posts them together.
func (p *Profile) save(w http.ResponseWriter, r *http.Request) {
	userID, row, ok := p.person(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, avatarMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(avatarMaxBytes + (1 << 20)); err != nil {
		writeProfileError(w, http.StatusBadRequest, "That form could not be read. Try again.")
		return
	}

	first := strings.TrimSpace(r.PostFormValue("nameFirst"))
	last := strings.TrimSpace(r.PostFormValue("nameLast"))
	if first == "" || last == "" {
		writeProfileError(w, http.StatusBadRequest, "A first name and a last name are both needed.")
		return
	}
	if len(first) > nameLimit || len(last) > nameLimit {
		writeProfileError(w, http.StatusBadRequest, "A name holds at most 255 characters.")
		return
	}

	// The new file is written before the row points at it, so a failed write
	// leaves the old picture in place rather than a pointer to nothing.
	kept := row.AvatarFile
	remove := r.PostFormValue("removeAvatar") != ""
	if fileField(r, "avatar") {
		if p.Pictures == nil {
			writeProfileError(w, http.StatusServiceUnavailable, "This server keeps no pictures yet.")
			return
		}
		data, ok := readPicture(w, r, "avatar", avatarMaxBytes, avatarTypes)
		if !ok {
			return
		}
		name, err := p.Pictures.Save(data)
		if err != nil {
			writeProfileError(w, http.StatusServiceUnavailable, "That picture could not be stored.")
			return
		}
		kept = name
	} else if remove {
		kept = ""
	}

	if err := SaveName(r.Context(), p.Store, userID, first, last); err != nil {
		// The new file is not in the row and never will be, so it goes again.
		if kept != row.AvatarFile {
			p.forget(kept)
		}
		p.fail(w, err, "The name could not be saved.")
		return
	}
	if kept != row.AvatarFile {
		if err := savePicture(r.Context(), p.Store, userID, avatarColumn, kept); err != nil {
			p.forget(kept)
			p.fail(w, err, "The picture could not be saved.")
			return
		}
		p.forget(row.AvatarFile)
	}
	p.answer(w, r, userID)
}

// saveSignature stores the PNG the pad drew. It is saved on a press of its own,
// not with the name: a half-drawn signature riding along with a name change is
// what the reference's second card exists to prevent.
func (p *Profile) saveSignature(w http.ResponseWriter, r *http.Request) {
	userID, row, ok := p.person(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, signatureMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(signatureMaxBytes + (1 << 20)); err != nil {
		writeProfileError(w, http.StatusBadRequest, "That signature could not be read. Draw it again.")
		return
	}
	if p.Pictures == nil {
		writeProfileError(w, http.StatusServiceUnavailable, "This server keeps no pictures yet.")
		return
	}
	data, ok := readPicture(w, r, "signature", signatureMaxBytes, signatureTypes)
	if !ok {
		return
	}
	name, err := p.Pictures.Save(data)
	if err != nil {
		writeProfileError(w, http.StatusServiceUnavailable, "That signature could not be stored.")
		return
	}
	if err := savePicture(r.Context(), p.Store, userID, signatureColumn, name); err != nil {
		p.forget(name)
		p.fail(w, err, "The signature could not be saved.")
		return
	}
	p.forget(row.SignatureFile)
	p.answer(w, r, userID)
}

// clearSignature forgets the saved signature, and deletes the file rather than
// only the pointer the reference also removes.
func (p *Profile) clearSignature(w http.ResponseWriter, r *http.Request) {
	userID, row, ok := p.person(w, r)
	if !ok {
		return
	}
	if err := savePicture(r.Context(), p.Store, userID, signatureColumn, ""); err != nil {
		p.fail(w, err, "The signature could not be removed.")
		return
	}
	p.forget(row.SignatureFile)
	p.answer(w, r, userID)
}

// avatar serves the signed-in person's own picture, and nothing else: there is
// no filename in the address, so there is no other file to ask for.
func (p *Profile) avatar(w http.ResponseWriter, r *http.Request) {
	_, row, ok := p.person(w, r)
	if !ok {
		return
	}
	p.servePicture(w, row.AvatarFile)
}

// signature serves the saved handwritten signature, under the same rule.
func (p *Profile) signature(w http.ResponseWriter, r *http.Request) {
	_, row, ok := p.person(w, r)
	if !ok {
		return
	}
	p.servePicture(w, row.SignatureFile)
}

func (p *Profile) servePicture(w http.ResponseWriter, file string) {
	if file == "" || p.Pictures == nil {
		writeProfileError(w, http.StatusNotFound, "There is no picture yet.")
		return
	}
	data, err := p.Pictures.Read(file)
	if err != nil {
		writeProfileError(w, http.StatusNotFound, "There is no picture yet.")
		return
	}
	// No-store rather than a year: this address outlives the picture behind it,
	// so a cached copy would be the previous face. The reference can cache for
	// good because a new upload gets a new random filename, and this route has
	// no filename to change.
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// answer replies with the row as it now reads, so the screen redraws from the
// row rather than from what it hoped the save did.
func (p *Profile) answer(w http.ResponseWriter, r *http.Request, userID int32) {
	row, err := LoadProfile(r.Context(), p.Store, userID)
	if err != nil {
		p.fail(w, err, "The profile could not be read back.")
		return
	}
	writeProfileJSON(w, http.StatusOK, row.ProfileSettings)
}

// person resolves the session, refuses everybody else, and reads the row.
func (p *Profile) person(w http.ResponseWriter, r *http.Request) (int32, ProfileRow, bool) {
	if p.Store == nil || p.Sessions == nil {
		writeProfileError(w, http.StatusServiceUnavailable, "This server keeps no profiles yet.")
		return 0, ProfileRow{}, false
	}
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		writeProfileError(w, http.StatusUnauthorized, "Sign in first.")
		return 0, ProfileRow{}, false
	}
	sess, err := p.Sessions.Open(cookie.Value)
	if err != nil {
		writeProfileError(w, http.StatusUnauthorized, "Sign in first.")
		return 0, ProfileRow{}, false
	}
	row, err := LoadProfile(r.Context(), p.Store, sess.UserID)
	if err != nil {
		if errors.Is(err, ErrNoUser) {
			writeProfileError(w, http.StatusUnauthorized, "Sign in first.")
			return 0, ProfileRow{}, false
		}
		writeProfileError(w, http.StatusInternalServerError, "The server could not read that.")
		return 0, ProfileRow{}, false
	}
	// The cookie is only current while the password hash is the one it was
	// minted for, which is how a reset ends the sessions the old one minted.
	if !p.Sessions.Match(sess, row.Password) {
		writeProfileError(w, http.StatusUnauthorized, "Sign in first.")
		return 0, ProfileRow{}, false
	}
	return sess.UserID, row, true
}

// fail writes the sentence a refused save gets. A row that vanished is a stale
// session, not a server fault.
func (p *Profile) fail(w http.ResponseWriter, err error, sentence string) {
	if errors.Is(err, ErrNoUser) {
		writeProfileError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	writeProfileError(w, http.StatusInternalServerError, sentence)
}

// forget deletes a file the row no longer points at. Best effort: a leftover
// file is untidy, a save that failed after it is not.
func (p *Profile) forget(file string) {
	if file == "" || p.Pictures == nil {
		return
	}
	_ = os.Remove(filepath.Join(p.Pictures.Dir, filepath.Base(file)))
}

// fileField reports whether the request carried that file input at all. A form
// with an empty file input sends an empty part, which is "keep the picture you
// have", and is not the same as a file.
func fileField(r *http.Request, field string) bool {
	if r.MultipartForm == nil {
		return false
	}
	return len(r.MultipartForm.File[field]) > 0
}

// readPicture reads one file input and refuses what this screen cannot keep: a
// type it cannot draw, or a body over its ceiling. It answers the bytes, and
// writes the refusal itself.
func readPicture(w http.ResponseWriter, r *http.Request, field string, limit int, allowed map[string]bool) ([]byte, bool) {
	file, _, err := r.FormFile(field)
	if err != nil {
		writeProfileError(w, http.StatusBadRequest, "No picture arrived. Pick it again.")
		return nil, false
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		writeProfileError(w, http.StatusBadRequest, "That picture could not be read. Try again.")
		return nil, false
	}
	if len(data) > limit {
		writeProfileError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("A picture can be at most %d MB. Pick a smaller one.", limit>>20))
		return nil, false
	}
	// The bytes decide the type, not the name the browser sent: a .png that is
	// really a JPEG is stored as what it is.
	if kind := http.DetectContentType(data); !allowed[kind] {
		writeProfileError(w, http.StatusBadRequest, "That file is not a picture this screen can use.")
		return nil, false
	}
	return data, true
}

func writeProfileJSON(w http.ResponseWriter, status int, body ProfileSettings) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeProfileError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
