package pipeline

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/zotero"
)

func plannedCollection(r index.Review, cfg config.Config) index.CollectionDestination {
	if r.CollectionID != "" {
		return index.CollectionDestination{Key: r.CollectionID}
	}
	if wd, ok := config.FindWatchDir(cfg.WatchDirs, r.WatchDir); ok {
		if wd.CollectionID != "" {
			return index.CollectionDestination{Key: wd.CollectionID}
		}
		leaf := wd.CollectionName
		if leaf == "" {
			leaf = "inbox"
		}
		return index.CollectionDestination{Leaf: leaf}
	}
	if r.WatchDir != "" {
		return index.CollectionDestination{Leaf: filepath.Base(r.WatchDir)}
	}
	return index.CollectionDestination{Key: cfg.Zotero.DefaultCollectionID}
}

// Read-only. A preview can name a collection before it exists in Zotero.
func (p *Pipeline) previewCollection(r *index.Review) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p.describeCollection(ctx, r, p.getCfg(), make(map[[2]string]string))
}

func (p *Pipeline) describeCollection(ctx context.Context, r *index.Review, cfg config.Config, paths map[[2]string]string) {
	dest := plannedCollection(*r, cfg)
	old := r.Destination
	if old != nil {
		if r.Started {
			dest = *old
		} else if dest.Key != "" && old.Key == dest.Key {
			dest.Path = old.Path
		}
	}
	switch {
	case dest.Leaf != "":
		dest.Path = zotero.RootCollectionName + " / " + dest.Leaf
	case dest.Key != "":
		ref := [2]string{r.ServerID, dest.Key}
		path, lookedUp := paths[ref]
		if !lookedUp {
			if client, err := p.Zotero.ForServer(r.ServerID); err == nil && ctx.Err() == nil {
				path, _ = client.CollectionPath(ctx, dest.Key)
			}
			paths[ref] = path
		}
		if path != "" {
			dest.Path = path
		}
	}
	r.Destination = &dest
}

// Learning a key for the displayed automatic path, or a readable name for
// an already displayed key, does not change which collection was approved.
func destinationChanged(before, after *index.CollectionDestination) bool {
	if before == nil || *before == *after {
		return false
	}
	if before.Key != "" && before.Key == after.Key {
		return before.Path != "" && after.Path != "" && before.Path != after.Path
	}
	if before.Leaf != "" && after.Key != "" && before.Path == after.Path {
		return false
	}
	return true
}

// Existing reviews already in SQLite get the same preview as newly recognized files.
func (p *Pipeline) PendingReviews() ([]index.Review, error) {
	p.reviewMu.Lock()
	rows, err := p.Index.Reviews()
	p.reviewMu.Unlock()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cfg := p.getCfg()
	paths := make(map[[2]string]string)
	type update struct {
		id, revision string
		dest         index.CollectionDestination
		bump         bool
	}
	var updates []update
	for i := range rows {
		r := &rows[i]
		before := r.Destination
		p.describeCollection(ctx, r, cfg, paths)
		if before != nil && *before == *r.Destination {
			continue
		}
		upd := update{id: r.ID, revision: r.Revision, dest: *r.Destination}
		if destinationChanged(before, r.Destination) {
			upd.bump = true
			r.Revision = rand.Text()
			upd.revision = r.Revision
		}
		updates = append(updates, upd)
	}
	if len(updates) == 0 {
		return rows, nil
	}

	p.reviewMu.Lock()
	defer p.reviewMu.Unlock()
	for _, upd := range updates {
		current, err := p.Index.Review(upd.id)
		if err != nil || current.Started {
			continue
		}
		before := current.Destination
		current.Destination = &upd.dest
		if upd.bump && destinationChanged(before, current.Destination) {
			current.Revision = upd.revision
		}
		if err = p.Index.UpdateReview(current); err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].ID == upd.id {
				rows[i] = current
				break
			}
		}
	}
	return rows, nil
}

// Only approval can materialize an automatic collection. Pin the resulting key
// for retries even if the folder mapping is later edited.
func (p *Pipeline) resolveCollection(r *index.Review, client *zotero.Client) (string, error) {
	dest := r.Destination
	if dest.Leaf == "" {
		return dest.Key, nil
	}
	key, err := client.EnsureChildCollection(dest.Leaf)
	if err != nil {
		return "", err
	}
	leaf := dest.Leaf
	dest.Leaf, dest.Key = "", key
	if err = p.Index.UpdateReview(*r); err != nil {
		return "", err
	}
	if p.PersistCollectionID != nil {
		p.PersistCollectionID(r.WatchDir, leaf, key)
	}
	return key, nil
}
