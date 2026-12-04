package meta

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"pdf-watcher/internal/extract"
)

type Resolver struct {
	Crossref     *CrossrefClient
	PubMed       *PubMedClient
	Models       []*OpenAIClient
	OnModelError func(string, error)
}

type ResolveInput struct {
	Path, Text     string
	LayoutPage     func() string
	PDFPath        string // Original PDF to send if local identification is insufficient.
	Title, Subject string // PDF Info title and subject, when present
}

const (
	NoMatch = "no catalogue record matched the document"

	WarnAIFailedPrefix = "AI identification failed:"
	WarnAIEmpty        = "AI did not identify this document"
)

var (
	referenceHeading = regexp.MustCompile("(?im)(?:^|\\n)\\s*(?:[0-9.]+\\s*)?(?:references|bibliography|参考文献)\\s*[:：]?(?:\\s*$|\\s*\\[?1[.\\]])")
	validPMID        = regexp.MustCompile("^[1-9][0-9]{0,8}$")
)

// IsAIFailure reports transient identification problems that should be retried later.
func IsAIFailure(rec Record) bool {
	return strings.HasPrefix(rec.Warn, WarnAIFailedPrefix) || rec.Warn == WarnAIEmpty
}

// titleKey tolerates PDF layout artifacts without stripping meaningful words like "supplement".
func titleKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func usefulTitle(s string) bool {
	n := utf8.RuneCountInString(titleKey(s))
	return n >= MinTitleNormLen && n <= 350
}

func frontMatter(text string) string {
	front := extract.FrontText(text, 3000)
	if start := referenceHeading.FindStringIndex(front); start != nil {
		front = front[:start[0]]
	}
	return strings.TrimSpace(front)
}

type docContext struct {
	path, title, subject, front, header string
	ids                                 IDs
	layout                              func() string
}

func (d *docContext) supported(rec Record) bool {
	key := titleKey(rec.Title)
	if key == "" {
		return false
	}
	if key == titleKey(d.title) || (usefulTitle(rec.Title) && strings.Contains(d.header, key)) {
		return true
	}
	for _, line := range strings.Split(d.front, "\n") {
		if titleKey(line) == key {
			return true
		}
	}
	return false
}

func (d *docContext) refreshFront(front string) {
	d.front = front
	d.header = titleKey(front)
}

func (d *docContext) applyLayout() bool {
	if d.layout == nil {
		return false
	}
	layout := frontMatter(d.layout())
	d.layout = nil
	if layout == "" {
		return false
	}
	d.refreshFront(layout)
	return true
}

func newDocContext(in ResolveInput) docContext {
	front := frontMatter(in.Text)
	layout := in.LayoutPage
	if front == "" && layout != nil {
		front = frontMatter(layout())
		layout = nil
	}
	ids := MergeIDs(ExtractIDs(in.Subject), ExtractIDs(front))
	ids = MergeIDs(ids, ExtractIDsFromPath(in.Path))
	return docContext{
		path: in.Path, title: strings.TrimSpace(in.Title), subject: in.Subject,
		front: front, header: titleKey(front), ids: ids, layout: layout,
	}
}

// Resolve picks the main-article or supplement identification path.
func (r *Resolver) Resolve(in ResolveInput) Record {
	if IsSupplement(in.Path) {
		return r.ResolveSupplement(in)
	}
	return r.ResolveFull(in)
}

// ResolveSupplement identifies the parent paper for supporting files.
// Empty model hints are not a failure: filename family matching can still attach later.
func (r *Resolver) ResolveSupplement(in ResolveInput) Record {
	doc := newDocContext(in)
	hints, _, aiErr := r.modelParentHints(in, doc.front)
	if aiErr != nil {
		return reviewRecord(in.Path, WarnAIFailedPrefix+" "+aiErr.Error())
	}

	pathIDs := ExtractIDsFromPath(in.Path)
	// Prefer path + model parent IDs. Body text of SI is full of reference DOIs.
	ids := MergeIDs(pathIDs, hints.parentIdentifiers())
	if ids != (IDs{}) {
		hit, err := r.lookupIDs(ids)
		if err != nil {
			return reviewRecord(in.Path, err.Error())
		}
		if hit.Title != "" {
			pathOK := pathIDs != (IDs{}) && confirmsIDs(hit, pathIDs)
			titleOK := usefulTitle(hints.Title) && (titleKey(hints.Title) == titleKey(hit.Title) ||
				strings.Contains(titleKey(hit.Title), titleKey(hints.Title)) ||
				strings.Contains(titleKey(hints.Title), titleKey(hit.Title)))
			if pathOK || hints.matches(hit) || titleOK {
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
			return reviewRecord(in.Path, err.Error())
		}
		if hints.matches(hit) && confirmsIDs(hit, ids) {
			return hit
		}
	}

	rec := reviewRecord(in.Path, NoMatch)
	// Keep parent cues on the placeholder so index matching can still find an ingested paper.
	if usefulTitle(hints.Title) {
		rec.Title = hints.Title
	}
	if ids := hints.parentIdentifiers(); ids != (IDs{}) {
		rec.DOI, rec.PMID, rec.PMCID = ids.DOI, ids.PMID, ids.PMCID
	} else if pathIDs := ExtractIDsFromPath(in.Path); pathIDs != (IDs{}) {
		rec.DOI, rec.PMID, rec.PMCID = pathIDs.DOI, pathIDs.PMID, pathIDs.PMCID
	}
	return rec
}

func (r *Resolver) ResolveFull(in ResolveInput) Record {
	doc := newDocContext(in)
	hints, hasPage, aiErr := r.modelHints(in, doc.front)
	if aiErr != nil {
		return reviewRecord(in.Path, WarnAIFailedPrefix+" "+aiErr.Error())
	}
	if hints == (searchHints{}) {
		return reviewRecord(in.Path, WarnAIEmpty)
	}
	modelSupports := func(rec Record) bool {
		if rec.Title == "" {
			return false
		}
		if usefulTitle(hints.Title) && titleKey(hints.Title) == titleKey(rec.Title) {
			return true
		}
		candidate := hints.identifiers(doc.front, hasPage)
		return candidate != (IDs{}) && confirmsIDs(rec, candidate)
	}

	rec, err := r.lookupIDs(doc.ids)
	if err != nil {
		return reviewRecord(in.Path, err.Error())
	}
	if doc.supported(rec) && modelSupports(rec) {
		return rec
	}

	rec, ok, err := r.corroborateAfterLayout(&doc, rec, modelSupports)
	if err != nil {
		return reviewRecord(in.Path, err.Error())
	}
	if ok {
		return rec
	}

	if hit, ok, err := r.corroborateWithAIHints(&doc, hints, hasPage, rec); ok || err != nil {
		if err != nil {
			return reviewRecord(in.Path, err.Error())
		}
		return hit
	}

	if hit, ok, err := r.corroborateByTitleHints(&doc, hints, modelSupports); ok || err != nil {
		if err != nil {
			return reviewRecord(in.Path, err.Error())
		}
		return hit
	}
	return reviewRecord(in.Path, NoMatch)
}

func (r *Resolver) corroborateAfterLayout(doc *docContext, rec Record, modelSupports func(Record) bool) (Record, bool, error) {
	if !doc.applyLayout() {
		return rec, false, nil
	}
	if doc.supported(rec) && modelSupports(rec) {
		return rec, true, nil
	}
	layoutIDs := MergeIDs(ExtractIDs(doc.subject), ExtractIDs(doc.front))
	layoutIDs = MergeIDs(layoutIDs, ExtractIDsFromPath(doc.path))
	if layoutIDs == (IDs{}) || layoutIDs == doc.ids {
		return rec, false, nil
	}
	doc.ids = layoutIDs
	hit, err := r.lookupIDs(doc.ids)
	if err != nil {
		return Record{}, false, err
	}
	if doc.supported(hit) && modelSupports(hit) {
		return hit, true, nil
	}
	return hit, false, nil
}

func (r *Resolver) corroborateWithAIHints(doc *docContext, hints searchHints, hasPage bool, rec Record) (Record, bool, error) {
	if hints == (searchHints{}) {
		return Record{}, false, nil
	}
	visual := hasPage && usefulTitle(hints.Title) && strings.TrimSpace(hints.FirstAuthorLastName) != ""
	candidate := hints.identifiers(doc.front, visual)
	if candidate != (IDs{}) {
		candidate = MergeIDs(candidate, doc.ids)
		hit := rec
		var err error
		if candidate != doc.ids {
			hit, err = r.lookupIDs(candidate)
		}
		if err != nil {
			return Record{}, false, err
		}
		if confirmsIDs(hit, doc.ids) && (doc.supported(hit) || (visual && hints.matches(hit))) {
			hit.Source += "+ai-id"
			return hit, true, nil
		}
	}
	if usefulTitle(hints.Title) && hints.FirstAuthorLastName != "" {
		hit, err := r.lookupTitle(hints.Title)
		if err != nil {
			return Record{}, false, err
		}
		if hints.matches(hit) && confirmsIDs(hit, doc.ids) && confirmsIDs(hit, candidate) {
			return hit, true, nil
		}
	}
	return Record{}, false, nil
}

func (r *Resolver) corroborateByTitleHints(doc *docContext, hints searchHints, modelSupports func(Record) bool) (Record, bool, error) {
	var modelTitle string
	if usefulTitle(hints.Title) && strings.Contains(doc.header, titleKey(hints.Title)) {
		modelTitle = hints.Title
	}
	seen := map[string]bool{}
	for _, hint := range []string{doc.title, modelTitle, TitleFromFilename(doc.path), TitleFromText(doc.front)} {
		key := titleKey(hint)
		if seen[key] || !usefulTitle(hint) || (key != titleKey(doc.title) && !strings.Contains(doc.header, key)) {
			continue
		}
		seen[key] = true
		hit, err := r.lookupTitle(hint)
		if err != nil {
			return Record{}, false, err
		}
		if !doc.supported(hit) || !modelSupports(hit) || !confirmsIDs(hit, doc.ids) {
			continue
		}
		if authorInHeader(hit, doc.front) {
			return hit, true, nil
		}
	}
	return Record{}, false, nil
}

// Try each configured model once. A valid reply ends failover. Conflicting
// catalogue evidence is handled by the resolver, never by polling more models.
func (r *Resolver) modelHints(in ResolveInput, front string) (searchHints, bool, error) {
	return r.runModels(in, front, false)
}

func (r *Resolver) modelParentHints(in ResolveInput, front string) (searchHints, bool, error) {
	return r.runModels(in, front, true)
}

func (r *Resolver) runModels(in ResolveInput, front string, parent bool) (searchHints, bool, error) {
	if len(r.Models) == 0 {
		return searchHints{}, false, errors.New("configure an AI model and API key")
	}
	if in.PDFPath == "" && front == "" {
		if parent {
			// Filename-only supplements can still attach via FileFamilyKey.
			return searchHints{}, false, nil
		}
		return searchHints{}, false, errors.New("no text available for AI identification")
	}
	var lastErr error
	for _, model := range r.Models {
		var hints searchHints
		var err error
		if in.PDFPath != "" || front != "" {
			if parent {
				hints, err = model.searchParentHints(front, in.PDFPath)
			} else {
				hints, err = model.searchHints(front, in.PDFPath)
			}
			if err == nil {
				if hints.Title != "" || hints.IDs != (IDs{}) {
					return hints, in.PDFPath != "", nil
				}
				// Empty JSON is a valid "no cues" answer; stop failover for supplements.
				if parent {
					return searchHints{}, in.PDFPath != "", nil
				}
				lastErr = nil
				continue
			}
		}
		if err != nil {
			lastErr = err
			if r.OnModelError != nil {
				r.OnModelError(model.Model, err)
			}
		}
	}
	return searchHints{}, false, lastErr
}

func authorInHeader(rec Record, front string) bool {
	// Match complete surname tokens in the opening excerpt.
	words := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }), " ")
	}
	tokens := " " + strings.ReplaceAll(words(front), words(rec.Title), " ") + " "
	for _, c := range rec.Creators {
		family := strings.ToLower(strings.TrimSpace(c.LastName))
		if utf8.RuneCountInString(family) < 2 {
			continue
		}
		if strings.Contains(tokens, " "+family+" ") || (looksChineseName(family) && strings.Contains(tokens, family)) {
			return true
		}
	}
	return false
}

func (r *Resolver) lookupTitle(title string) (Record, error) {
	var cr, pm Record
	var err error
	if r.Crossref != nil {
		cr, err = r.Crossref.byTitle(title)
		if errors.Is(err, errAmbiguous) {
			return Record{}, err
		}
	}
	if r.PubMed != nil {
		term := "\"" + strings.ReplaceAll(title, "\"", "") + "\"[Title]"
		hit, err := r.PubMed.byQuery(term)
		if errors.Is(err, errAmbiguous) {
			return Record{}, err
		}
		if err == nil && titleKey(hit.Title) == titleKey(title) {
			pm = hit
		}
	}
	return combineRecords(cr, pm)
}

func (r *Resolver) lookupIDs(ids IDs) (Record, error) {
	var cr, pm Record
	if ids.DOI != "" && r.Crossref != nil {
		cr, _ = r.Crossref.LookupDOI(ids.DOI)
	}
	if r.PubMed != nil {
		switch {
		case ids.PMID != "":
			pm, _ = r.PubMed.ByPMID(ids.PMID)
		case ids.PMCID != "":
			pm, _ = r.PubMed.ByPMCID(ids.PMCID)
		case ids.DOI != "":
			pm, _ = r.PubMed.ByDOI(ids.DOI)
		}
	}
	rec, err := combineRecords(cr, pm)
	if err != nil || rec.Title == "" {
		return rec, err
	}
	if !confirmsIDs(rec, ids) {
		return Record{}, errors.New("catalogue did not confirm all supplied identifiers")
	}
	return rec, nil
}

func confirmsIDs(rec Record, ids IDs) bool {
	return (ids.DOI == "" || strings.EqualFold(rec.DOI, ids.DOI)) &&
		(ids.PMID == "" || rec.PMID == ids.PMID) &&
		(ids.PMCID == "" || strings.EqualFold(rec.PMCID, ids.PMCID))
}

func combineRecords(cr, pm Record) (Record, error) {
	if cr.Title == "" {
		return pm, nil
	}
	if pm.Title == "" {
		return cr, nil
	}
	if !RecordsAgree(cr, pm) {
		return Record{}, errors.New("Crossref/PubMed disagree")
	}
	rec := mergeVerified(cr, pm)
	rec.Source = "crossref+pubmed"
	return rec, nil
}

func RecordsAgree(a, b Record) bool {
	if a.DOI != "" && b.DOI != "" {
		return strings.EqualFold(a.DOI, b.DOI)
	}
	return usefulTitle(a.Title) && titleKey(a.Title) == titleKey(b.Title)
}

func mergeVerified(cr, pm Record) Record {
	out := cr // Crossref fields preferred when both agree
	if out.DOI == "" {
		out.DOI = pm.DOI
	}
	if out.PMID == "" {
		out.PMID = pm.PMID
	}
	if out.PMCID == "" {
		out.PMCID = pm.PMCID
	}
	if out.AbstractNote == "" {
		out.AbstractNote = pm.AbstractNote
	}
	if out.Date == "" {
		out.Date = pm.Date
	}
	if out.PublicationTitle == "" {
		out.PublicationTitle = pm.PublicationTitle
	}
	if len(out.Creators) == 0 {
		out.Creators = pm.Creators
	}
	return out
}
