package pipeline

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"pdf-watcher/internal/index"
	"pdf-watcher/internal/meta"
	"pdf-watcher/internal/zotero"
)

func zoteroKey() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	var b [8]byte
	rand.Read(b[:])
	for i, c := range b {
		b[i] = alphabet[c&31]
	}
	return string(b[:])
}

func (p *Pipeline) notifyReview(r index.Review) {
	if p.OnReview != nil {
		p.OnReview(r)
	}
}

func titleNorm(rec meta.Record) string {
	if meta.CanMatchByTitle(rec.Title, rec.Source) {
		return meta.CatalogueTitle(rec.Title)
	}
	return ""
}

// parentHint builds the lookup used to hang a supplement onto an ingested paper.
func parentHint(r index.Review) index.Record {
	rec := r.Record
	hint := index.Record{DOI: rec.DOI, PMID: rec.PMID, PMCID: rec.PMCID, TitleNorm: titleNorm(rec), FamilyKey: r.LookupFamily}
	if !r.Supplement {
		return hint
	}
	// Unverified supplements may still carry the parent title/DOI from the model or filename.
	if hint.TitleNorm == "" {
		title := strings.TrimSpace(rec.Title)
		title = strings.TrimPrefix(title, "[待核验] ")
		if len([]rune(meta.CatalogueTitle(title))) >= meta.MinTitleNormLen {
			hint.TitleNorm = meta.CatalogueTitle(title)
		}
	}
	if hint.FamilyKey == "" {
		hint.FamilyKey = meta.FileFamilyKey(r.Path)
	}
	return hint
}

func (p *Pipeline) resolveTarget(r *index.Review, client *zotero.Client) error {
	hit, err := p.Index.FindVerifiedParent(r.ServerID, parentHint(*r))
	if err != nil {
		return err
	}
	r.TargetKey, r.Target = "", meta.Record{}
	if hit == nil {
		return nil
	}
	item, err := client.Item(hit.ItemKey)
	if err != nil {
		return err
	}
	if item == nil || item.Deleted != 0 {
		// Before removing a stale mapping, verify that this read came from the same library.
		server, err := client.Probe()
		if err != nil {
			return err
		}
		if server != r.ServerID {
			return errors.New("Zotero library changed / Zotero 库已切换")
		}
		return p.Index.DeleteByItemKey(r.ServerID, hit.ItemKey)
	}
	if item.DOI != "" && hit.DOI != "" && !strings.EqualFold(item.DOI, hit.DOI) {
		return nil
	}
	r.TargetKey, r.Target = hit.ItemKey, item.Record
	r.Target.PMID, r.Target.PMCID, r.Target.Source = hit.PMID, hit.PMCID, hit.Source
	return nil
}

func (p *Pipeline) stageReview(r index.Review, auto bool) error {
	p.reviewMu.Lock()
	defer p.reviewMu.Unlock()
	found, err := p.Index.FindByHash(r.ServerID, r.FileHash)
	if err != nil || found != nil {
		return err
	}
	// Keep AI/batch role; filename patterns still force SI when the caller left it unset.
	r.Supplement = r.Supplement || meta.IsSupplement(r.Path)
	p.previewCollection(&r)
	client, targetErr := p.Zotero.ForServer(r.ServerID)
	if targetErr == nil {
		targetErr = p.resolveTarget(&r, client)
	}
	added, err := p.Index.AddReview(&r)
	if err != nil || !added {
		return err
	}
	p.Log.Infof(r.Path, "review", "queued id=%s target=%s", r.ID, r.TargetKey)
	if targetErr != nil {
		p.notifyReview(r)
		return targetErr
	}
	if auto && !(r.Supplement && r.TargetKey == "") && (strings.HasPrefix(r.Record.Source, "crossref") || strings.HasPrefix(r.Record.Source, "pubmed")) {
		if err := p.commitReview(&r); err != nil {
			p.notifyReview(r)
			return err
		}
		return nil
	}
	p.notifyReview(r)
	return nil
}

func (p *Pipeline) ReviewAction(id, revision, action string) error {
	p.reviewMu.Lock()
	defer p.reviewMu.Unlock()
	r, err := p.Index.Review(id)
	if err != nil {
		return err
	}
	if revision != r.Revision {
		return errors.New("review changed; reopen details / 请重新核对详情")
	}
	if action == "discard" {
		if r.Started {
			return errors.New("import already started / 已开始写入，请重试完成")
		}
		return p.Index.RemoveReview(id)
	}
	if action != "approve" {
		return errors.New("unknown review action")
	}
	err = p.commitReview(&r)
	if err != nil {
		p.Log.Error(r.Path, "review", err.Error())
	}
	return err
}

func (p *Pipeline) commitReview(r *index.Review) error {
	server, err := p.Zotero.Probe()
	if err != nil {
		return err
	}
	if server != r.ServerID {
		return errors.New("Zotero library changed / Zotero 库已切换")
	}
	client, err := p.Zotero.ForServer(server)
	if err != nil {
		return err
	}
	hash, err := zotero.FileMD5(r.Path)
	if err != nil {
		return err
	}
	if hash != r.FileHash {
		return errors.New("source file changed / 原文件已改变，请重新识别")
	}
	previous := r.Destination
	p.previewCollection(r)
	if !r.Started && destinationChanged(previous, r.Destination) {
		r.Revision = rand.Text()
		if err = p.Index.UpdateReview(*r); err != nil {
			return err
		}
		p.notifyReview(*r)
		return errors.New("collection changed; review again / 目标文集已改变，请重新确认")
	}
	if !r.Started {
		priorKey, priorTitle := r.TargetKey, r.Target.Title
		if err = p.resolveTarget(r, client); err != nil {
			return err
		}
		if r.TargetKey != priorKey || r.Target.Title != priorTitle {
			r.Revision = rand.Text()
			if err = p.Index.UpdateReview(*r); err != nil {
				return err
			}
			p.notifyReview(*r)
			return errors.New("target changed; review again / 目标文献已改变，请重新确认")
		}
		if r.Supplement && r.TargetKey == "" {
			return errors.New("waiting for the main paper / 等待正文入库后核对目标文献")
		}
		r.ParentKey = r.TargetKey
		if r.ParentKey == "" {
			// Another approved copy may already have created its parent before an interrupted upload.
			pending, err := p.Index.Reviews()
			if err != nil {
				return err
			}
			for _, other := range pending {
				if other.ID != r.ID && other.ServerID == r.ServerID && other.Started && other.TargetKey == "" && samePaper(other.Record, r.Record) {
					return errors.New("finish the earlier import for this paper first / 请先重试这篇论文之前的入库任务")
				}
			}
			r.ParentKey = zoteroKey()
		}
		r.AttachmentKey = zoteroKey()
		r.Started = true
		if err = p.Index.UpdateReview(*r); err != nil {
			return err
		}
	}
	coll, err := p.resolveCollection(r, client)
	if err != nil {
		return err
	}
	parent, err := client.Item(r.ParentKey)
	if err != nil {
		return err
	}
	if r.TargetKey != "" {
		if parent == nil || parent.Deleted != 0 || parent.Title != r.Target.Title {
			return errors.New("confirmed parent is missing or changed / 目标文献已改变")
		}
		if err = client.AddItemToCollection(r.ParentKey, coll); err != nil {
			return err
		}
	} else if parent == nil {
		key, err := client.CreateParent(r.ParentKey, r.Record, coll)
		if err != nil {
			return err
		}
		if key != r.ParentKey {
			return fmt.Errorf("unexpected parent key %s", key)
		}
	} else if parent.Deleted != 0 || parent.Title != r.Record.Title || parent.ItemType != "journalArticle" {
		return errors.New("unexpected item at reserved parent key")
	}
	attachment, err := client.Item(r.AttachmentKey)
	if err != nil {
		return err
	}
	if attachment == nil {
		key, err := client.CreateAttachment(r.AttachmentKey, r.ParentKey, r.Path)
		if err != nil {
			return err
		}
		if key != r.AttachmentKey {
			return fmt.Errorf("unexpected attachment key %s", key)
		}
	} else if attachment.Deleted != 0 || attachment.ItemType != "attachment" || attachment.ParentItem != r.ParentKey || attachment.Filename != filepath.Base(r.Path) {
		return errors.New("unexpected item at reserved attachment key")
	}
	if attachment == nil || attachment.MD5 == "" {
		if err = client.UploadFile(r.AttachmentKey, r.Path, r.FileHash); err != nil {
			return err
		}
	} else if !strings.EqualFold(attachment.MD5, r.FileHash) {
		return errors.New("attachment contents differ")
	}
	rec := r.Record
	if r.TargetKey != "" && r.LookupFamily != "" {
		rec = r.Target
	}
	err = p.Index.FinishReview(r.ID, index.Record{ServerID: r.ServerID, FileHash: r.FileHash, Path: r.Path, DOI: rec.DOI, PMID: rec.PMID, PMCID: rec.PMCID, TitleNorm: titleNorm(rec), FamilyKey: meta.FileFamilyKey(r.Path), ItemKey: r.ParentKey, AttachmentKey: r.AttachmentKey, Source: rec.Source})
	if err == nil {
		p.Log.Infof(r.Path, "done", "item=%s att=%s coll=%s", r.ParentKey, r.AttachmentKey, coll)
		if r.TargetKey == "" {
			p.refreshSupplements(r.ServerID, client)
		}
	}
	return err
}

// A supplement may arrive before its main paper. Once a parent exists,
// replace the waiting notification with an actionable, versioned proposal.
func (p *Pipeline) refreshSupplements(server string, client *zotero.Client) {
	rows, err := p.Index.Reviews()
	if err != nil {
		p.Log.Error("-", "review", err.Error())
		return
	}
	for _, r := range rows {
		if r.ServerID != server || !r.Supplement || r.TargetKey != "" || r.Started {
			continue
		}
		if err := p.resolveTarget(&r, client); err != nil {
			p.Log.Warn(r.Path, "review", err.Error())
			continue
		}
		if r.TargetKey != "" {
			r.Revision = rand.Text()
			if err := p.Index.UpdateReview(r); err != nil {
				p.Log.Error(r.Path, "review", err.Error())
				continue
			}
			p.notifyReview(r)
		}
	}
}

// Refresh links that could not be read when Zotero last disconnected.
func (p *Pipeline) refreshWaiting() {
	p.reviewMu.Lock()
	defer p.reviewMu.Unlock()
	server, err := p.Zotero.Probe()
	if err != nil {
		return
	}
	if client, err := p.Zotero.ForServer(server); err == nil {
		p.refreshSupplements(server, client)
	}
}

func samePaper(a, b meta.Record) bool {
	for _, ids := range [][2]string{{a.DOI, b.DOI}, {a.PMID, b.PMID}, {a.PMCID, b.PMCID}} {
		if ids[0] != "" && ids[1] != "" {
			return strings.EqualFold(ids[0], ids[1])
		}
	}
	key := titleNorm(a)
	return key != "" && key == titleNorm(b)
}
