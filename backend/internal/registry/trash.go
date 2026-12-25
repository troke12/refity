package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
)

// The trash. Deleting still takes effect at once: a deleted tag, image or repository cannot be pulled.
// What makes it restorable:
//
//	tag, image: the manifest is kept in the database, and while it is there the garbage collection counts
//	            everything it mentions as in use, so the layers stay where they are
//	repository: the folder is moved to registry/.trash/<id>-<time>, and the rows are kept in the database
//
// ".trash" cannot be the name of a group, so nothing in there can be reached through the registry API.
// Images a cleanup removes do not come here: their point is to free the space.

const (
	trashKey         = "trash"
	trashDefaultDays = 7
	trashMaxDays     = 365
)

var (
	// ErrUploadsPending: moving the folder now would leave the files still being uploaded behind.
	ErrUploadsPending = errors.New("images of this repository are still being uploaded to storage, try again in a few minutes")
	// ErrTrashGone: the item is due and is being deleted.
	ErrTrashGone = errors.New("this item is already being deleted for good")
	// ErrIncomplete: something the image consists of is no longer stored.
	ErrIncomplete = errors.New("parts of this image are no longer in storage")
	// ErrTagTaken: the tag was pushed again since.
	ErrTagTaken = errors.New("the tag exists again with other content")
	// ErrStorage: the storage could not be reached, nothing has changed.
	ErrStorage = errors.New("storage did not answer, nothing has changed, try again")

	trashMu sync.Mutex // restoring an item and starting to delete it exclude each other
	purgeMu sync.Mutex // one purge at a time
)

// TrashSettings says how long deleted things can be restored; 0 days switches the trash off.
type TrashSettings struct {
	Days int `json:"days"`
}

func LoadTrashSettings(d *database.Database) (TrashSettings, error) {
	s := TrashSettings{Days: trashDefaultDays}
	v, ok, err := d.GetSetting(trashKey)
	if err != nil || !ok {
		return s, err
	}
	return s, json.Unmarshal([]byte(v), &s)
}

func SaveTrashSettings(d *database.Database, s TrashSettings) error {
	if s.Days < 0 || s.Days > trashMaxDays {
		return fmt.Errorf("days must be between 0 (off) and %d", trashMaxDays)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return d.SetSetting(trashKey, string(b))
}

// newTrashItem returns an item to fill in, or nil when the trash is off.
func newTrashItem(ctx context.Context, d *database.Database, kind, repo string) (*database.TrashItem, error) {
	if d == nil {
		return nil, nil
	}
	s, err := LoadTrashSettings(d)
	if err != nil || s.Days <= 0 {
		return nil, err
	}
	now := time.Now()
	return &database.TrashItem{Kind: kind, Repository: repo, DeletedBy: auth.ActorFrom(ctx).Name,
		DeletedAt: now, ExpiresAt: now.Add(time.Duration(s.Days) * 24 * time.Hour)}, nil
}

// trashFolder has the time in it because ids start again after an older database was restored, while the
// folders of the lost items are still there.
func trashFolder(t database.TrashItem) string {
	return fmt.Sprintf(".trash/%d-%d", t.ID, t.DeletedAt.Unix())
}

// trashMoves lists the folders of a repository and where they go in the trash. The folder of a one-word
// repository is also where the group of that name would live, so only its own two parts are moved.
func trashMoves(t database.TrashItem) [][2]string {
	repo := t.Repository
	from, to := "registry/"+repo, "registry/"+trashFolder(t)
	if strings.Contains(repo, "/") {
		return [][2]string{{from, to}}
	}
	return [][2]string{{from + "/blobs", to + "/blobs"}, {from + "/manifests", to + "/manifests"}}
}

func moveFolder(ctx context.Context, drv sftp.StorageDriver, from, to string) error {
	err := drv.Move(ctx, from, to)
	if err == nil {
		return nil
	}
	// The rename may have happened although its answer got lost.
	_, there := drv.Stat(ctx, to)
	_, here := drv.Stat(ctx, from)
	if isNotFound(here) && (there == nil || isNotFound(there)) {
		return nil // moved, or there never was a folder
	}
	return err
}

// DeleteRepository takes a repository away: into the trash, or for good when permanent is set or the
// trash is off. Either way its folder is only moved here and deleted in the background, because one
// request cannot wait for thousands of files.
func DeleteRepository(ctx context.Context, drv sftp.StorageDriver, d *database.Database, repo string, permanent bool) (trashed bool, err error) {
	ctx, cancel := deleteContext(ctx)
	defer cancel()
	item, err := newTrashItem(ctx, d, database.TrashRepository, repo)
	if err != nil {
		return false, err
	}
	trashed = item != nil && !permanent
	if !trashed {
		now := time.Now()
		item = &database.TrashItem{Repository: repo, DeletedBy: auth.ActorFrom(ctx).Name, DeletedAt: now, ExpiresAt: now}
	}
	if sp := blobSpool(); trashed && sp != nil && len(sp.Pending("registry/"+repo+"/")) > 0 {
		return false, ErrUploadsPending
	}
	// Held until the folder has moved, so that nothing starts to delete or restore the half-made item.
	trashMu.Lock()
	defer trashMu.Unlock()
	item.ID, err = d.TrashRepository(*item)
	if err != nil {
		return false, err
	}
	PurgeRepo(repo)
	deleteCounter(repo).Add(1)
	moves := trashMoves(*item)
	for _, m := range moves {
		if err = moveFolder(ctx, drv, m[0], m[1]); err != nil {
			break
		}
	}
	deleteCounter(repo).Add(1)
	if err != nil {
		log.Printf("[DELETE] Repository %s: moving its folder failed, taking the delete back: %v", repo, err)
		if rerr := d.RestoreRepository(item.ID); rerr != nil {
			return false, errors.Join(err, rerr)
		}
		goBackground(func(ctx context.Context) { undoMoves(ctx, drv, moves) })
		return false, ErrStorage
	}
	log.Printf("[DELETE] Repository %s removed (trash=%v)", repo, trashed)
	if !trashed {
		startPurge(drv, d)
	}
	return trashed, nil
}

// undoMoves makes sure that folders are back in their place once the storage answers again.
func undoMoves(ctx context.Context, drv sftp.StorageDriver, moves [][2]string) {
	for _, m := range moves {
		for {
			_, err := drv.Stat(ctx, m[1])
			if err == nil {
				err = moveFolder(ctx, drv, m[1], m[0])
			}
			if err == nil || isNotFound(err) {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}
}

// startPurge deletes what is due in the background.
func startPurge(drv sftp.StorageDriver, d *database.Database) {
	run := func(ctx context.Context) {
		if _, err := purgeExpired(ctx, drv, d); err != nil {
			log.Printf("[TRASH] %v", err)
		}
	}
	if !goBackground(run) {
		run(context.Background())
	}
}

// PurgeTrash deletes an item for good; id 0 empties the trash.
func PurgeTrash(d *database.Database, id int64) error {
	trashMu.Lock()
	err := d.ExpireTrash(id, time.Now())
	trashMu.Unlock()
	if err == nil {
		startPurge(sftpDriver, d)
	}
	return err
}

// purgeExpired deletes everything that is due and returns how many items that were. The layers of tags
// and images are left to the next garbage collection.
func purgeExpired(ctx context.Context, drv sftp.StorageDriver, d *database.Database) (n int, err error) {
	purgeMu.Lock()
	defer purgeMu.Unlock()
	trashMu.Lock() // whoever was restoring one of them is done now, and nobody can start any more
	items, err := d.ExpiredTrash(time.Now())
	trashMu.Unlock()
	if err != nil {
		return 0, err
	}
	for _, t := range items {
		if t.Kind == database.TrashRepository {
			if err := drv.DeleteRepositoryFolder(ctx, trashFolder(t)); err != nil && !isNotFound(err) {
				return n, fmt.Errorf("deleting %s for good: %w", t.Repository, err)
			}
		}
		if err := d.DeleteTrash(t.ID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RestoreResult says what came back.
type RestoreResult struct {
	Item database.TrashItem
	// Skipped tags exist again with other content.
	Skipped []string
}

// RestoreTrash brings an item back.
func RestoreTrash(ctx context.Context, d *database.Database, id int64) (res RestoreResult, err error) {
	if sftpDriver == nil {
		return res, ErrStorage
	}
	trashMu.Lock()
	defer trashMu.Unlock()
	res.Skipped = []string{}
	res.Item, err = d.GetTrash(id)
	if err != nil {
		return res, err
	}
	if !res.Item.ExpiresAt.After(time.Now()) {
		return res, ErrTrashGone
	}
	ctx, cancel := deleteContext(ctx)
	defer cancel()
	if res.Item.Kind == database.TrashRepository {
		return res, restoreRepository(ctx, d, res.Item)
	}
	return res, restoreImage(ctx, d, &res)
}

func restoreRepository(ctx context.Context, d *database.Database, t database.TrashItem) error {
	if _, err := d.GetRepository(t.Repository); err == nil {
		return database.ErrNameTaken
	}
	moves := trashMoves(t)
	for _, m := range moves {
		if err := moveFolder(ctx, sftpDriver, m[1], m[0]); err != nil {
			log.Printf("[TRASH] Restoring %s: %v", t.Repository, err)
			back := make([][2]string, len(moves))
			for i, m := range moves {
				back[i] = [2]string{m[1], m[0]}
			}
			goBackground(func(ctx context.Context) { undoMoves(ctx, sftpDriver, back) })
			return ErrStorage
		}
	}
	if err := d.RestoreRepository(t.ID); err != nil {
		for _, m := range moves {
			err = errors.Join(err, moveFolder(ctx, sftpDriver, m[0], m[1]))
		}
		return err
	}
	autoEnsureGroupForPush(t.Repository)
	return nil
}

func restoreImage(ctx context.Context, d *database.Database, res *RestoreResult) error {
	t := res.Item
	if _, err := d.GetRepository(t.Repository); err != nil {
		return database.ErrNotFound
	}
	manifest := []byte(t.Content)
	if err := checkComplete(ctx, t.Repository, manifest); err != nil {
		return err
	}
	digest := manifestDigests(manifest)[0]
	var tags []string
	for _, tag := range t.Tags {
		data, err := readManifest(ctx, manifestPathOf(t.Repository, tag))
		switch {
		case err == nil && !manifestHasDigest(data, digest):
			res.Skipped = append(res.Skipped, tag)
		case err == nil || isNotFound(err):
			tags = append(tags, tag)
		default:
			return ErrStorage
		}
	}
	if t.Kind == database.TrashTag && len(tags) == 0 {
		return ErrTagTaken
	}
	for _, ref := range append([]string{digest}, tags...) {
		if err := storeManifest(ctx, d, t.Repository, ref, manifest, true, nil); err != nil {
			return err
		}
	}
	return d.DeleteTrash(t.ID)
}

// checkComplete notes everything the manifest needs, so that a running cleanup leaves it alone, and then
// makes sure that it is all there.
func checkComplete(ctx context.Context, repo string, manifest []byte) error {
	ctx, release := manySmallCalls(ctx)
	defer release()
	return checkCompleteAt(ctx, repo, manifest, 0)
}

func checkCompleteAt(ctx context.Context, repo string, manifest []byte, depth int) error {
	if _, err := protectReferences(ctx, repo, manifest); err != nil {
		return ErrStorage
	}
	if isMirrored(repo) {
		return nil // what is missing is fetched again
	}
	var m struct {
		manifestDoc
		Config descriptor `json:"config"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return ErrIncomplete
	}
	var blobs []string
	for _, l := range append(m.Layers, m.Config) {
		if validDigest.MatchString(l.Digest) {
			blobs = append(blobs, l.Digest)
		}
	}
	err := forEach(ctx, blobs, func(digest string) error {
		ok, err := objectExistsErr(ctx, blobPathOf(repo, digest))
		if err != nil {
			return ErrStorage
		}
		if !ok {
			return fmt.Errorf("%w: layer %s", ErrIncomplete, digest)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, child := range childManifests(manifest) {
		data, err := readManifest(ctx, manifestPathOf(repo, child))
		if isNotFound(err) {
			return fmt.Errorf("%w: manifest %s", ErrIncomplete, child)
		}
		if err != nil {
			return ErrStorage
		}
		if depth < 3 {
			if err := checkCompleteAt(ctx, repo, data, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// TagImage makes tag point at an image that is already in the repository, named by tag or digest. It is
// a push without the upload, so it obeys the same rules.
func TagImage(ctx context.Context, d *database.Database, repo, source, tag string) (digest string, err error) {
	if sftpDriver == nil {
		return "", ErrStorage
	}
	ctx, cancel := deleteContext(ctx)
	defer cancel()
	if isMirrored(repo) {
		return "", ErrMirrorReadOnly
	}
	manifest, err := resolveManifest(ctx, d, repo, source)
	if isNotFound(err) {
		return "", ErrManifestNotFound
	}
	if err != nil {
		return "", ErrStorage
	}
	if err := checkComplete(ctx, repo, manifest); err != nil {
		return "", err
	}
	digest = manifestDigests(manifest)[0]
	e := Event{Action: ActionMoveTag, Detail: "now " + shortDigest(digest)}
	if ValidateTag(source) {
		e.Detail += ", like " + source
	}
	if old, err := d.GetImage(repo, tag); err == nil && old.Digest != digest {
		e.Detail += ", before " + shortDigest(old.Digest)
	}
	// By digest too: a tag may be all that is left of an image.
	if err := storeManifest(ctx, d, repo, digest, manifest, true, nil); err != nil {
		return "", err
	}
	return digest, storeManifest(ctx, d, repo, tag, manifest, true, &e)
}

func shortDigest(digest string) string {
	if len(digest) < 19 {
		return digest
	}
	return digest[7:19]
}
