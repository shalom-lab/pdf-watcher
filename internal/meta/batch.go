package meta

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"pdf-watcher/internal/extract"
)

const (
	batchAttrPrompt = `你将收到同一批文献文件的PDF（可能仅含前几页）或文本。先只做归属，不要编造检索链接。
为每个 FILE_ID 判断 role：main（正文）、supplement（补充材料/附录/SI/mmc/ESM）、unknown。
把属于同一篇论文的文件分到同一 group（短字符串即可）。supplement 可填 parentId 指向同组 main 的 FILE_ID。
可参考 knownEntries 中本程序已核验入库的准确题录（DOI/PMID/标题），但不要输出未在文件或 knownEntries 中出现的标识符。
仅返回 JSON：{"files":[{"id":"f1","role":"main","group":"g1","confidence":"high","parentId":""}]}
confidence 取 high|medium|low。找不到就 unknown，group 可自拟。`

	batchCatalogPrompt = `你将收到同一归属组内的PDF（可能仅含前几页）或文本，以及 knownEntries（已核验准确题录）与 attributions（上一轮归属）。
请为组内每个 FILE_ID 抽出所属主论文的 title、firstAuthorLastName、DOI、PMID、PMCID。
main 填该正文自身；supplement 填其父篇主论文（不是补充材料自己的小标题）。
优先使用文件内信息与 knownEntries；忽略参考文献列表里的其它论文。不要编造 PMID/DOI。
仅返回 JSON：{"files":[{"id":"f1","title":"","firstAuthorLastName":"","DOI":"","PMID":"","PMCID":""}]}`
)

// BatchFile is one watched document included in a multi-file AI round.
type BatchFile struct {
	ID, Path, Name string
	PDFPath        string // PDF upload; empty => send Text
	Text           string
	Title, Subject string // PDF Info fields from local extract
}

// KnownEntry is a previously verified catalogue row used as grounding context.
type KnownEntry struct {
	Title, DOI, PMID, PMCID, FamilyKey, FileName string
}

// FileAttribution is Round A output for one file.
type FileAttribution struct {
	ID, Role, Group, Confidence, ParentID string
}

// BatchResult is the verified-or-placeholder record after both AI rounds + catalogue checks.
type BatchResult struct {
	Path, Role, Group, LookupFamily string
	Supplement                      bool
	Record                          Record
}

type attrReply struct {
	Files []FileAttribution `json:"files"`
}

type catalogReply struct {
	Files []searchHintsFile `json:"files"`
}

type searchHintsFile struct {
	ID string `json:"id"`
	searchHints
}

// Identify is the single recognition entry: Round A attribution, Round B catalogue hints,
// then Crossref/PubMed corroboration. A one-file batch skips the AI attribution round and
// uses local filename roles so solo and multi-file paths share the same verify core.
func (r *Resolver) Identify(files []BatchFile, known []KnownEntry) ([]BatchResult, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(r.Models) == 0 {
		return nil, fmt.Errorf("configure an AI model and API key")
	}
	byID := map[string]BatchFile{}
	for _, f := range files {
		byID[f.ID] = f
	}

	var attrs []FileAttribution
	var lastErr error
	if len(files) == 1 {
		attrs = localAttributions(files)
	} else {
		for _, model := range r.Models {
			attrs, lastErr = model.attributeBatch(files, known)
			if lastErr == nil && len(attrs) > 0 {
				break
			}
			if lastErr != nil && r.OnModelError != nil {
				r.OnModelError(model.Model, lastErr)
			}
		}
		if lastErr != nil && len(attrs) == 0 {
			return nil, lastErr
		}
	}
	attrs = normalizeAttributions(files, attrs)

	groups := map[string][]FileAttribution{}
	for _, a := range attrs {
		groups[a.Group] = append(groups[a.Group], a)
	}

	out := make([]BatchResult, 0, len(files))
	for _, groupID := range groupOrder(attrs) {
		members := groups[groupID]
		var batch []BatchFile
		for _, a := range members {
			if f, ok := byID[a.ID]; ok {
				batch = append(batch, f)
			}
		}
		hintByID := make(map[string]searchHints)
		var received bool
		for _, model := range r.Models {
			hints, err := model.catalogBatch(batch, members, known)
			if err != nil {
				lastErr = err
				if r.OnModelError != nil {
					r.OnModelError(model.Model, err)
				}
				continue
			}
			received = true
			for _, h := range hints {
				if _, exists := hintByID[h.ID]; !exists && (usefulTitle(h.Title) || h.parentIdentifiers() != (IDs{})) {
					hintByID[h.ID] = h.searchHints
				}
			}
			if allIdentified(members, hintByID) {
				break
			}
		}
		if !received {
			return nil, lastErr
		}
		for _, a := range members {
			f := byID[a.ID]
			rec := r.recordFromHints(f, a, hintByID[a.ID])
			out = append(out, BatchResult{
				Path: f.Path, Role: a.Role, Group: a.Group,
				Supplement:   a.Role == "supplement" || IsSupplement(f.Path),
				LookupFamily: FileFamilyKey(f.Path),
				Record:       rec,
			})
		}
	}
	return out, nil
}

func allIdentified(members []FileAttribution, hints map[string]searchHints) bool {
	for _, m := range members {
		if _, ok := hints[m.ID]; !ok {
			return false
		}
	}
	return true
}

func localAttributions(files []BatchFile) []FileAttribution {
	out := make([]FileAttribution, 0, len(files))
	for _, f := range files {
		role := "main"
		if IsSupplement(f.Path) {
			role = "supplement"
		}
		out = append(out, FileAttribution{ID: f.ID, Role: role, Group: "g-" + f.ID, Confidence: "high"})
	}
	return out
}

// recordFromHints turns model/path cues into a catalogue-backed or placeholder Record.
func (r *Resolver) recordFromHints(f BatchFile, attr FileAttribution, hints searchHints) Record {
	if attr.Role != "supplement" && !IsSupplement(f.Path) {
		in := ResolveInput{Path: f.Path, PDFPath: f.PDFPath, Text: f.Text, Title: f.Title, Subject: f.Subject}
		if f.PDFPath != "" {
			in.LayoutPage = func() string {
				text, _ := extract.LayoutPage(f.PDFPath)
				return text
			}
		}
		return r.verifyMain(in, hints)
	}
	// Supplement text often cites unrelated papers. Only use parent cues.
	pathIDs := ExtractIDsFromPath(f.Path)
	ids := MergeIDs(pathIDs, hints.parentIdentifiers())
	if ids != (IDs{}) {
		hit, err := r.lookupIDs(ids)
		if err != nil {
			return reviewRecord(f.Path, err.Error())
		}
		if hit.Title != "" {
			pathOK := pathIDs != (IDs{}) && confirmsIDs(hit, pathIDs)
			titleOK := usefulTitle(hints.Title) && titleKey(hints.Title) == titleKey(hit.Title)
			if pathOK || titleOK {
				if !pathOK {
					hit.Source += "+ai-id"
				}
				return hit
			}
		}
	}
	if usefulTitle(hints.Title) && hints.FirstAuthorLastName != "" {
		hit, err := r.lookupTitle(hints.Title)
		if err != nil {
			return reviewRecord(f.Path, err.Error())
		}
		if hints.matches(hit) && confirmsIDs(hit, ids) {
			return hit
		}
	}
	rec := reviewRecord(f.Path, NoMatch)
	if usefulTitle(hints.Title) {
		rec.Title = hints.Title
	}
	rec.DOI, rec.PMID, rec.PMCID = ids.DOI, ids.PMID, ids.PMCID
	return rec
}

func normalizeAttributions(files []BatchFile, attrs []FileAttribution) []FileAttribution {
	byID := map[string]FileAttribution{}
	for _, a := range attrs {
		a.ID = strings.TrimSpace(a.ID)
		a.Role = strings.ToLower(strings.TrimSpace(a.Role))
		switch a.Role {
		case "main", "supplement", "unknown":
		default:
			a.Role = "unknown"
		}
		if a.Group == "" {
			a.Group = "g-" + a.ID
		}
		byID[a.ID] = a
	}
	out := make([]FileAttribution, 0, len(files))
	for _, f := range files {
		a, ok := byID[f.ID]
		if !ok {
			a = FileAttribution{ID: f.ID, Role: "unknown", Group: "g-" + f.ID, Confidence: "low"}
		}
		// Filename rules win over the model: mmc/SI/附件 must stay supplements.
		if IsSupplement(f.Path) {
			a.Role = "supplement"
		} else if a.Role == "unknown" || a.Role == "" {
			a.Role = "main"
		}
		if a.Group == "" {
			a.Group = "g-" + a.ID
		}
		a.ID = f.ID
		out = append(out, a)
	}
	return out
}

func groupOrder(attrs []FileAttribution) []string {
	seen := map[string]bool{}
	var order []string
	for _, a := range attrs {
		if !seen[a.Group] {
			seen[a.Group] = true
			order = append(order, a.Group)
		}
	}
	return order
}

func (c *OpenAIClient) attributeBatch(files []BatchFile, known []KnownEntry) ([]FileAttribution, error) {
	user := "按 FILE_ID 返回归属 JSON。\n" + knownJSON(known)
	raw, err := c.completeFiles(batchAttrPrompt, user, files, batchTimeout(c, len(files)))
	if err != nil {
		return nil, err
	}
	var reply attrReply
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return nil, err
	}
	return reply.Files, nil
}

func (c *OpenAIClient) catalogBatch(files []BatchFile, attrs []FileAttribution, known []KnownEntry) ([]searchHintsFile, error) {
	payload, _ := json.Marshal(map[string]any{"attributions": attrs, "knownEntries": known})
	user := "按 FILE_ID 返回主论文题录 JSON。\n" + string(payload)
	raw, err := c.completeFiles(batchCatalogPrompt, user, files, batchTimeout(c, len(files)))
	if err != nil {
		return nil, err
	}
	var reply catalogReply
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return nil, err
	}
	return reply.Files, nil
}

func batchTimeout(c *OpenAIClient, n int) int {
	sec := 120
	if c.HTTP != nil && c.HTTP.Timeout > 0 {
		sec = int(c.HTTP.Timeout.Seconds())
	}
	if need := 60 + n*30; need > sec {
		sec = need
	}
	if sec > 600 {
		sec = 600
	}
	return sec
}

func knownJSON(known []KnownEntry) string {
	if len(known) == 0 {
		return `knownEntries: []`
	}
	b, _ := json.Marshal(map[string]any{"knownEntries": known})
	return string(b)
}

func (c *OpenAIClient) completeFiles(instructions, userText string, files []BatchFile, timeoutSec int) (string, error) {
	if c.APIKey == "" {
		return "", fmt.Errorf("no api key")
	}
	client := c
	if timeoutSec > 0 {
		client = c.withTimeout(timeoutSec)
	}
	var ids []string
	defer func() {
		for _, id := range ids {
			client.removePDF(id)
		}
	}()
	content := make([]map[string]string, 0, len(files)*2+1)
	for _, f := range files {
		name := f.Name
		if name == "" {
			name = filepath.Base(f.Path)
		}
		if f.PDFPath != "" {
			id, err := client.uploadPDF(f.PDFPath)
			if err != nil {
				return "", fmt.Errorf("%s: %w", name, err)
			}
			ids = append(ids, id)
			label := fmt.Sprintf("FILE_ID=%s NAME=%s", f.ID, name)
			if client.PDFPages > 0 {
				label += fmt.Sprintf(" (pages 1-%d)", client.PDFPages)
			}
			content = append(content,
				map[string]string{"type": "input_file", "file_id": id},
				map[string]string{"type": "input_text", "text": label},
			)
			continue
		}
		text := frontMatter(f.Text)
		if text == "" {
			text = "(no extractable text)"
		}
		content = append(content, map[string]string{
			"type": "input_text",
			"text": fmt.Sprintf("FILE_ID=%s NAME=%s\n%s", f.ID, name, text),
		})
	}
	content = append(content, map[string]string{"type": "input_text", "text": userText})
	return client.completeJSON(instructions, content)
}
