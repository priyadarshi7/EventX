package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
)

type ImageStore interface {
	GetOwnEvent(ctx context.Context, arg db.GetOwnEventParams) (db.Event, error)
	ReserveEventImage(ctx context.Context, arg db.ReserveEventImageParams) (db.EventImage, error)
	ReserveWithinQuota(ctx context.Context, arg db.ReserveWithinQuotaParams) (db.EventImage, error)
	GetEventImage(ctx context.Context, arg db.GetEventImageParams) (db.EventImage, error)
	GetEventImageByID(ctx context.Context, id uuid.UUID) (db.EventImage, error)
	MarkEventImageReady(ctx context.Context, arg db.MarkEventImageReadyParams) (db.EventImage, error)
	DeleteEventImage(ctx context.Context, arg db.DeleteEventImageParams) (db.EventImage, error)
	DeleteStaleUploads(ctx context.Context, arg db.DeleteStaleUploadsParams) ([]string, error)
	ListEventImages(ctx context.Context, eventID uuid.UUID) ([]db.EventImage, error)
	ListPublicEventImages(ctx context.Context, eventID uuid.UUID) ([]db.EventImage, error)
	ListImagesForReview(ctx context.Context, review string) ([]db.ListImagesForReviewRow, error)
	PublishEventImage(ctx context.Context, arg db.PublishEventImageParams) (db.EventImage, error)
	RejectEventImage(ctx context.Context, arg db.RejectEventImageParams) (db.EventImage, error)
	SyncEventPoster(ctx context.Context, id uuid.UUID) error
}

const (
	kindPoster  = "poster"
	kindBanner  = "banner"
	kindGallery = "gallery"

	// What the browser sends is already shrunk, so these are generous.
	maxImageBytes = 3 << 20
	maxThumbBytes = 512 << 10
	maxImageSide  = 2400
	maxThumbSide  = 640

	// DefaultStorageLimit is what one partner's pictures may take in total.
	DefaultStorageLimit = 100 << 20
	// MaxPictureBytes is the most one picture (with its small copy) can take.
	MaxPictureBytes = maxImageBytes + maxThumbBytes

	// Longer than an upload link lives, so nothing still in flight is swept away.
	staleUploadAfter = time.Hour
	// Storage calls must finish inside the server's 10 s write timeout.
	storageTimeout = 7 * time.Second
	// Checking and publishing hold a whole picture in memory: bound how many at once.
	maxConcurrentPictures = 4
)

// imageRules: how many of a kind an event may have, and the smallest picture that still looks
// right where that kind is shown. Two posters and banners leave room to upload a replacement
// while the current one stays live.
var imageRules = map[string]struct{ max, minWidth, minHeight int }{
	kindPoster:  {max: 2, minWidth: 400, minHeight: 500},
	kindBanner:  {max: 2, minWidth: 800, minHeight: 300},
	kindGallery: {max: 8, minWidth: 400, minHeight: 300},
}

// A picture is two files, the full one and a small one, stored under one base name.
func fullName(base string) string  { return base + ".jpg" }
func thumbName(base string) string { return base + "_thumb.jpg" }

// checkedName is where catalog keeps its own checked copy of an unapproved picture, in the
// private area. Upload links are only ever made for names without this prefix.
func checkedName(name string) string { return "checked/" + name }

// newFileKey names one stored copy of a picture. Every attempt to store one uses a fresh
// name, and only the attempt the database accepts is remembered. So two requests working on
// the same picture can never overwrite or delete each other's files.
func newFileKey(img db.EventImage) string { return img.StorageKey + "/" + uuid.NewString() }

// errStorage marks a failure of object storage, as opposed to the database.
var errStorage = errors.New("storage failed")

// Images manages an event's pictures. media is nil when no storage is configured: published
// pictures still show, and uploading answers 503.
type Images struct {
	store ImageStore
	media media.Store
	auth  Middleware
	// quota is the storage allowance of one partner, in bytes.
	quota     int64
	busy      chan struct{}
	refresher Refresher // may be nil
}

// changed announces that what the public sees of an event is different now.
func (h *Images) changed(eventID uuid.UUID) {
	if h.refresher != nil {
		h.refresher.EventChanged(eventID)
	}
}

// changedIfPublic announces a change only for a picture the public can see (or could until
// now). Uploading, reviewing or deleting an unpublished one changes nothing for them.
func (h *Images) changedIfPublic(img db.EventImage) {
	if img.Url != nil {
		h.changed(img.EventID)
	}
}

func NewImages(s ImageStore, m media.Store) *Images {
	return &Images{store: s, media: m, auth: noAuth, quota: DefaultStorageLimit, busy: make(chan struct{}, maxConcurrentPictures)}
}

func (h *Images) WithAuth(mw Middleware) *Images { h.auth = mw; return h }

// Register adds the picture routes to the /events router.
func (h *Images) Register(r chi.Router) {
	r.Get("/{id}/images", h.listPublic)
	r.With(h.auth).Get("/{id}/images/mine", h.listOwn)
	r.With(h.auth).Post("/{id}/images", h.reserve)
	r.With(h.auth).Post("/{id}/images/{imageID}/complete", h.complete)
	r.With(h.auth).Delete("/{id}/images/{imageID}", h.remove)
}

// ---- JSON -------------------------------------------------------------------

// imageView is a picture as the API shows it. For an unapproved picture url and thumb_url are
// links that expire, so they only appear in answers to its owner or an admin.
type imageView struct {
	ID         uuid.UUID `json:"id"`
	EventID    uuid.UUID `json:"event_id"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	Review     string    `json:"review"`
	ReviewNote *string   `json:"review_note"`
	URL        *string   `json:"url"`
	ThumbURL   *string   `json:"thumb_url"`
	Width      *int32    `json:"width"`
	Height     *int32    `json:"height"`
	CreatedAt  time.Time `json:"created_at"`
}

// view must only be given an unapproved picture when the caller may see it.
func (h *Images) view(ctx context.Context, i db.EventImage) imageView {
	v := imageView{ID: i.ID, EventID: i.EventID, Kind: i.Kind, State: i.State, Review: i.Review, ReviewNote: i.ReviewNote,
		URL: i.Url, ThumbURL: i.ThumbUrl, Width: i.Width, Height: i.Height, CreatedAt: i.CreatedAt}
	if i.State == "ready" && i.Url == nil && i.FileKey != nil && h.media != nil {
		full, err := h.media.PrivateLink(ctx, checkedName(fullName(*i.FileKey)))
		thumb, thumbErr := h.media.PrivateLink(ctx, checkedName(thumbName(*i.FileKey)))
		if err := errors.Join(err, thumbErr); err != nil {
			slog.Warn("make picture link", "error", err)
		} else {
			v.URL, v.ThumbURL = &full, &thumb
		}
	}
	return v
}

type imageList struct {
	Items []imageView `json:"items"`
}

func (h *Images) views(ctx context.Context, rows []db.EventImage) imageList {
	out := make([]imageView, 0, len(rows))
	for _, r := range rows {
		out = append(out, h.view(ctx, r))
	}
	return imageList{out}
}

// ---- reading ----------------------------------------------------------------

// listPublic returns approved pictures only (the query decides that), which have public
// addresses of their own.
func (h *Images) listPublic(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	rows, err := h.store.ListPublicEventImages(r.Context(), id)
	if err != nil {
		internal(w, "list images", err)
		return
	}
	writeJSON(w, http.StatusOK, h.views(r.Context(), rows))
}

// ownEvent resolves {id} to an event the caller may manage. Someone else's event is a 404:
// the caller learns nothing about whether it exists.
func (h *Images) ownEvent(w http.ResponseWriter, r *http.Request) (db.Event, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return db.Event{}, false
	}
	ev, err := h.store.GetOwnEvent(r.Context(), db.GetOwnEventParams{ID: id, Owner: ownerScope(r.Context())})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "event not found")
		return db.Event{}, false
	}
	if err != nil {
		internal(w, "get own event", err)
		return db.Event{}, false
	}
	return ev, true
}

func (h *Images) listOwn(w http.ResponseWriter, r *http.Request) {
	ev, ok := h.ownEvent(w, r)
	if !ok {
		return
	}
	rows, err := h.store.ListEventImages(r.Context(), ev.ID)
	if err != nil {
		internal(w, "list own images", err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, h.views(r.Context(), rows))
}

// ---- uploading --------------------------------------------------------------

func (h *Images) configured(w http.ResponseWriter) bool {
	if h.media == nil {
		writeError(w, http.StatusServiceUnavailable, "uploads_not_configured", "picture uploads are not set up on this server")
		return false
	}
	return true
}

// reserve takes a place for one picture and returns the links to upload it to.
func (h *Images) reserve(w http.ResponseWriter, r *http.Request) {
	if !h.configured(w) {
		return
	}
	var req struct {
		Kind string `json:"kind"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	rule, known := imageRules[req.Kind]
	if !known {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "kind must be poster, banner or gallery")
		return
	}
	ev, ok := h.ownEvent(w, r)
	if !ok {
		return
	}
	h.sweepStale(r.Context(), ev.ID)

	// An admin's own upload needs no review; a partner's waits for one.
	admin := callerRole(r.Context()) == RoleAdmin
	review := "pending"
	if admin {
		review = "approved"
	}
	slots := make([]int32, rule.max)
	for i := range slots {
		slots[i] = int32(i)
	}
	id := uuid.New()
	params := db.ReserveEventImageParams{
		ID: id, EventID: ev.ID, Kind: req.Kind, Review: review, Slots: slots,
		StorageKey: "events/" + ev.ID.String() + "/" + id.String(),
	}
	take := func() (db.EventImage, error) { return h.store.ReserveEventImage(r.Context(), params) }
	if owner := callerID(r.Context()); !admin && owner != nil {
		take = func() (db.EventImage, error) {
			return h.store.ReserveWithinQuota(r.Context(), db.ReserveWithinQuotaParams{
				Image: params, Owner: *owner, LimitBytes: h.quota, ReservedBytes: MaxPictureBytes,
			})
		}
	}
	img, err := take()
	// Another upload took the same free slot a moment earlier: look again. Every retry means
	// somebody else got a place, so this ends once the slots are full.
	for attempt := 0; attempt < rule.max && pgCode(err) == pgUniqueViolation; attempt++ {
		img, err = take()
	}
	switch {
	case errors.Is(err, db.ErrStorageFull):
		writeError(w, http.StatusConflict, "storage_limit", "your pictures have used your storage allowance; delete some first")
		return
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusConflict, "too_many_images", "this event already has the most pictures of that kind; delete one first")
		return
	case err != nil:
		internal(w, "reserve image", err)
		return
	}

	full, err := h.media.PresignUpload(r.Context(), fullName(img.StorageKey))
	var thumb media.Upload
	if err == nil {
		thumb, err = h.media.PresignUpload(r.Context(), thumbName(img.StorageKey))
	}
	if err != nil {
		_, _ = h.store.DeleteEventImage(r.Context(), db.DeleteEventImageParams{ID: img.ID, EventID: ev.ID})
		storageDown(w, "presign upload", err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Image   imageView               `json:"image"`
		Uploads map[string]media.Upload `json:"uploads"`
	}{h.view(r.Context(), img), map[string]media.Upload{"full": full, "thumb": thumb}})
}

// acquire waits for a turn at handling picture bytes.
func (h *Images) acquire(ctx context.Context) (release func(), err error) {
	select {
	case h.busy <- struct{}{}:
		return func() { <-h.busy }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// complete is the browser saying "I have uploaded". Nothing it says is believed: the files
// are read from storage, cleaned, checked, and only then kept (or, for an admin's own
// upload, published). Safe to repeat.
func (h *Images) complete(w http.ResponseWriter, r *http.Request) {
	if !h.configured(w) {
		return
	}
	ev, ok := h.ownEvent(w, r)
	if !ok {
		return
	}
	img, ok := h.image(w, r, ev.ID)
	if !ok {
		return
	}
	if img.State == "ready" {
		if h.syncPoster(w, r, img) { // in case an earlier attempt stopped just before this
			h.changedIfPublic(img)
			writeJSON(w, http.StatusOK, h.view(r.Context(), img))
		}
		return
	}

	release, err := h.acquire(r.Context())
	if err != nil {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), storageTimeout)
	defer cancel()

	full, err := h.media.ReadPrivate(ctx, fullName(img.StorageKey), maxImageBytes)
	var thumb []byte
	if err == nil {
		thumb, err = h.media.ReadPrivate(ctx, thumbName(img.StorageKey), maxThumbBytes)
	}
	switch {
	case errors.Is(err, media.ErrNotFound):
		writeError(w, http.StatusConflict, "not_uploaded", "the picture has not arrived yet; upload it again")
		return
	case errors.Is(err, media.ErrTooLarge):
		h.refuse(w, r, img, "the picture is too large")
		return
	case err != nil:
		storageDown(w, "read upload", err)
		return
	}

	// From here on only the cleaned bytes are used: no camera data is ever kept.
	rule := imageRules[img.Kind]
	full, width, height, err := cleanPicture(full)
	if err != nil {
		h.refuse(w, r, img, "the file is not a JPEG picture")
		return
	}
	if width < rule.minWidth || height < rule.minHeight {
		h.refuse(w, r, img, "the picture is too small for a "+img.Kind)
		return
	}
	if width > maxImageSide || height > maxImageSide {
		h.refuse(w, r, img, "the picture is too large")
		return
	}
	thumb, thumbWidth, thumbHeight, err := cleanPicture(thumb)
	if err != nil || thumbWidth > maxThumbSide || thumbHeight > maxThumbSide {
		h.refuse(w, r, img, "the small copy of the picture is not valid")
		return
	}

	// Store the very bytes that were just checked, not "whatever is at the upload name now".
	fileKey := newFileKey(img)
	public := img.Review == "approved" // an admin's own upload
	var address, thumbAddress *string
	if public {
		var u, t string
		u, t, err = h.publish(ctx, fileKey, full, thumb)
		address, thumbAddress = &u, &t
	} else {
		err = h.keep(ctx, fileKey, full, thumb)
	}
	if err != nil {
		h.dropCopy(r.Context(), fileKey, public)
		storageDown(w, "store image", err) // the upload is still there: completing again works
		return
	}

	ready, err := h.store.MarkEventImageReady(r.Context(), db.MarkEventImageReadyParams{
		ID: img.ID, FileKey: fileKey, Url: address, ThumbUrl: thumbAddress,
		Width: int32(width), Height: int32(height), Bytes: int64(len(full) + len(thumb)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// A second "complete" won, or the picture was deleted while we worked.
		h.dropCopy(r.Context(), fileKey, public)
		ready, err = h.store.GetEventImage(r.Context(), db.GetEventImageParams{ID: img.ID, EventID: ev.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			h.discardUploads(r.Context(), img.StorageKey)
			writeError(w, http.StatusNotFound, "not_found", "picture not found")
			return
		}
	}
	if err != nil {
		// The copy stays: the update may have happened even though its answer was lost.
		internal(w, "mark image ready", err)
		return
	}
	h.discardUploads(r.Context(), img.StorageKey)
	if !h.syncPoster(w, r, ready) {
		return
	}
	h.changedIfPublic(ready)
	writeJSON(w, http.StatusOK, h.view(r.Context(), ready))
}

// cleanPicture strips everything but the picture from an uploaded file and reads its size.
func cleanPicture(data []byte) (clean []byte, width, height int, err error) {
	clean, err = media.CleanJPEG(data)
	if err != nil {
		return nil, 0, 0, err
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(clean))
	return clean, cfg.Width, cfg.Height, err
}

// publish writes both files where everyone can read them.
func (h *Images) publish(ctx context.Context, fileKey string, full, thumb []byte) (url, thumbURL string, err error) {
	url, err = h.media.Publish(ctx, fullName(fileKey), full)
	if err == nil {
		thumbURL, err = h.media.Publish(ctx, thumbName(fileKey), thumb)
	}
	return url, thumbURL, err
}

// keep writes both files where only a signed link can read them.
func (h *Images) keep(ctx context.Context, fileKey string, full, thumb []byte) error {
	if err := h.media.WritePrivate(ctx, checkedName(fullName(fileKey)), full); err != nil {
		return err
	}
	return h.media.WritePrivate(ctx, checkedName(thumbName(fileKey)), thumb)
}

// refuse throws away a picture that failed the checks, so it does not occupy a slot.
func (h *Images) refuse(w http.ResponseWriter, r *http.Request, img db.EventImage, why string) {
	if _, err := h.store.DeleteEventImage(r.Context(), db.DeleteEventImageParams{ID: img.ID, EventID: img.EventID}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internal(w, "delete refused image", err)
		return
	}
	h.discardUploads(r.Context(), img.StorageKey)
	writeError(w, http.StatusUnprocessableEntity, "invalid_image", why)
}

func (h *Images) image(w http.ResponseWriter, r *http.Request, eventID uuid.UUID) (db.EventImage, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "imageID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return db.EventImage{}, false
	}
	img, err := h.store.GetEventImage(r.Context(), db.GetEventImageParams{ID: id, EventID: eventID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "picture not found")
		return db.EventImage{}, false
	}
	if err != nil {
		internal(w, "get image", err)
		return db.EventImage{}, false
	}
	return img, true
}

// ---- removing ---------------------------------------------------------------

// remove deletes the row first: from that moment nobody is shown the picture. Removing the
// files afterwards is best effort; the worst case is an unused file in storage.
func (h *Images) remove(w http.ResponseWriter, r *http.Request) {
	ev, ok := h.ownEvent(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "imageID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	img, err := h.store.DeleteEventImage(r.Context(), db.DeleteEventImageParams{ID: id, EventID: ev.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "picture not found")
		return
	}
	if err != nil {
		internal(w, "delete image", err)
		return
	}
	if !h.syncPoster(w, r, img) {
		return
	}
	h.removeFiles(r.Context(), img)
	h.changedIfPublic(img)
	w.WriteHeader(http.StatusNoContent)
}

// syncPoster refreshes the event's poster when an approved poster appeared or disappeared.
// Nothing else touches it, so an event that still has an old linked poster keeps it.
func (h *Images) syncPoster(w http.ResponseWriter, r *http.Request, img db.EventImage) bool {
	if img.Kind != kindPoster || img.Review != "approved" || img.State != "ready" {
		return true
	}
	if err := h.store.SyncEventPoster(r.Context(), img.EventID); err != nil {
		internal(w, "sync poster", err)
		return false
	}
	return true
}

// cleanup is detached from the request: a browser that gives up must not leave files behind.
func cleanup(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// logLeft records files that could not be deleted. Nothing refers to them; they only take space.
func logLeft(errs ...error) {
	if err := errors.Join(errs...); err != nil {
		slog.Warn("picture file left in storage", "error", err)
	}
}

// discardUploads removes what the browser sent.
func (h *Images) discardUploads(ctx context.Context, uploadBase string) {
	if h.media == nil {
		return
	}
	ctx, cancel := cleanup(ctx)
	defer cancel()
	logLeft(h.media.DeletePrivate(ctx, fullName(uploadBase)), h.media.DeletePrivate(ctx, thumbName(uploadBase)))
}

// dropCopy removes one stored copy of a picture: the public one, or the private one.
func (h *Images) dropCopy(ctx context.Context, fileKey string, public bool) {
	if h.media == nil {
		return
	}
	ctx, cancel := cleanup(ctx)
	defer cancel()
	for _, name := range []string{fullName(fileKey), thumbName(fileKey)} {
		if public {
			logLeft(h.media.Unpublish(ctx, name))
		} else {
			logLeft(h.media.DeletePrivate(ctx, checkedName(name)))
		}
	}
}

// removeFiles deletes everything storage holds for the given pictures.
func (h *Images) removeFiles(ctx context.Context, pictures ...db.EventImage) {
	for _, p := range pictures {
		h.discardUploads(ctx, p.StorageKey)
		if p.FileKey != nil {
			h.dropCopy(ctx, *p.FileKey, p.Url != nil)
		}
	}
}

// sweepStale frees the places of uploads that were started and abandoned. It runs when
// the partner next uploads, so it needs no background job.
func (h *Images) sweepStale(ctx context.Context, eventID uuid.UUID) {
	keys, err := h.store.DeleteStaleUploads(ctx, db.DeleteStaleUploadsParams{EventID: eventID, OlderThan: time.Now().Add(-staleUploadAfter)})
	if err != nil {
		slog.Warn("sweep abandoned uploads", "error", err)
		return
	}
	for _, key := range keys {
		h.discardUploads(ctx, key)
	}
}

// forEvent notes an event's files before it is deleted (its rows go with it) and returns
// what to run once the deletion has happened.
func (h *Images) forEvent(ctx context.Context, eventID uuid.UUID) func() {
	rows, err := h.store.ListEventImages(ctx, eventID)
	if err != nil {
		slog.Warn("list pictures before deleting event", "error", err)
		return func() {}
	}
	return func() { h.removeFiles(ctx, rows...) }
}

// ---- admin review -----------------------------------------------------------

// approve makes a pending picture public: copy first, record second. If either step fails the
// picture stays pending and can be approved again. pgx.ErrNoRows means it was decided or
// deleted meanwhile.
func (h *Images) approve(ctx context.Context, img db.EventImage, note *string) (db.EventImage, error) {
	if img.FileKey == nil {
		return db.EventImage{}, pgx.ErrNoRows
	}
	release, err := h.acquire(ctx)
	if err != nil {
		return db.EventImage{}, err
	}
	defer release()
	sctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()

	full, err := h.media.ReadPrivate(sctx, checkedName(fullName(*img.FileKey)), maxImageBytes)
	var thumb []byte
	if err == nil {
		thumb, err = h.media.ReadPrivate(sctx, checkedName(thumbName(*img.FileKey)), maxThumbBytes)
	}
	if errors.Is(err, media.ErrNotFound) {
		// Someone else may have just published it, which removes the private copy.
		now, lookup := h.store.GetEventImageByID(ctx, img.ID)
		if errors.Is(lookup, pgx.ErrNoRows) || (lookup == nil && now.Review != "pending") {
			return db.EventImage{}, pgx.ErrNoRows
		}
	}
	if err != nil {
		return db.EventImage{}, fmt.Errorf("%w: %w", errStorage, err)
	}

	fileKey := newFileKey(img)
	url, thumbURL, err := h.publish(sctx, fileKey, full, thumb)
	if err != nil {
		h.dropCopy(ctx, fileKey, true)
		return db.EventImage{}, fmt.Errorf("%w: %w", errStorage, err)
	}
	approved, err := h.store.PublishEventImage(ctx, db.PublishEventImageParams{
		ID: img.ID, ReviewNote: note, FileKey: fileKey, Url: url, ThumbUrl: thumbURL,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		h.dropCopy(ctx, fileKey, true)
	}
	if err != nil {
		return db.EventImage{}, err
	}
	h.dropCopy(ctx, *img.FileKey, false)
	return approved, nil
}

// approveShown publishes the pictures that were approved along with their event: exactly the
// ids the admin was shown, so one uploaded a moment before the click is not waved through
// unseen. The event decision has already happened, so a failure here is only logged: that
// picture stays pending and appears in the picture review queue.
func (h *Images) approveShown(ctx context.Context, eventID uuid.UUID, ids []uuid.UUID) {
	if len(ids) == 0 {
		return
	}
	if h.media == nil {
		slog.Warn("pictures left pending: storage is not configured", "event_id", eventID)
		return
	}
	// One time limit for all of them, inside the server's write timeout.
	bounded, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()

	var wg sync.WaitGroup
	var posters atomic.Bool
	for _, id := range ids {
		wg.Add(1)
		go func() { // acquire (inside approve) limits how many run at once
			defer wg.Done()
			img, err := h.store.GetEventImage(bounded, db.GetEventImageParams{ID: id, EventID: eventID})
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && (img.State != "ready" || img.Review != "pending")) {
				return // not this event's, deleted, or already decided
			}
			if err == nil {
				img, err = h.approve(bounded, img, nil)
			}
			switch {
			case errors.Is(err, pgx.ErrNoRows):
			case err != nil:
				slog.Error("approve event picture", "event_id", eventID, "image_id", id, "error", err)
			case img.Kind == kindPoster:
				posters.Store(true)
			}
		}()
	}
	wg.Wait()
	if posters.Load() {
		if err := h.store.SyncEventPoster(ctx, eventID); err != nil {
			slog.Error("sync poster", "event_id", eventID, "error", err)
		}
	}
}

type reviewImage struct {
	imageView
	EventTitle string `json:"event_title"`
}

func (h *Images) listForReview(w http.ResponseWriter, r *http.Request) {
	status, ok := reviewStatus(w, r)
	if !ok {
		return
	}
	rows, err := h.store.ListImagesForReview(r.Context(), status)
	if err != nil {
		internal(w, "list images for review", err)
		return
	}
	items := make([]reviewImage, 0, len(rows))
	for _, row := range rows {
		items = append(items, reviewImage{h.view(r.Context(), row.EventImage), row.EventTitle})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, struct {
		Items []reviewImage `json:"items"`
	}{items})
}

func (h *Images) decide(w http.ResponseWriter, r *http.Request) {
	id, status, note, _, ok := decision(w, r)
	if !ok {
		return
	}
	notPending := func() {
		writeError(w, http.StatusConflict, "not_pending", "this picture is not waiting for review (already decided, or it does not exist)")
	}
	img, err := h.store.GetEventImageByID(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (img.State != "ready" || img.Review != "pending")) {
		notPending()
		return
	}
	if err != nil {
		internal(w, "get image for review", err)
		return
	}
	if status == "approved" {
		if !h.configured(w) {
			return
		}
		img, err = h.approve(r.Context(), img, note)
	} else {
		img, err = h.store.RejectEventImage(r.Context(), db.RejectEventImageParams{ID: id, ReviewNote: note})
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		notPending()
	case errors.Is(err, errStorage):
		storageDown(w, "publish image", err)
	case err != nil:
		internal(w, "review image", err)
	case h.syncPoster(w, r, img):
		h.changedIfPublic(img) // approved: it has a public address now
		writeJSON(w, http.StatusOK, h.view(r.Context(), img))
	}
}

func internal(w http.ResponseWriter, what string, err error) {
	slog.Error(what, "error", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

func storageDown(w http.ResponseWriter, what string, err error) {
	slog.Error(what, "error", err)
	writeError(w, http.StatusBadGateway, "storage_unavailable", "picture storage is not answering; try again shortly")
}
