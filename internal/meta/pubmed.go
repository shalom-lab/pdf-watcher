package meta

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type PubMedClient struct {
	HTTP  *http.Client
	Tool  string
	Email string
}

func NewPubMed(tool, email string, timeoutSec int) *PubMedClient {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	return &PubMedClient{
		HTTP:  &http.Client{Timeout: time.Duration(timeoutSec) * time.Second},
		Tool:  tool,
		Email: email,
	}
}

func (c *PubMedClient) byQuery(term string) (Record, error) {
	q := url.Values{}
	q.Set("db", "pubmed")
	q.Set("retmax", "2")
	q.Set("term", term)
	q.Set("retmode", "json")
	q.Set("tool", c.Tool)
	if c.Email != "" {
		q.Set("email", c.Email)
	}
	searchURL := "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/esearch.fcgi?" + q.Encode()
	resp, err := c.HTTP.Get(searchURL)
	if err != nil {
		return Record{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return Record{}, fmt.Errorf("pubmed search %d", resp.StatusCode)
	}
	var sr struct {
		ESearchResult struct {
			IDList []string `json:"idlist"`
		} `json:"esearchresult"`
	}
	if err := json.Unmarshal(body, &sr); err != nil {
		return Record{}, err
	}
	if len(sr.ESearchResult.IDList) > 1 {
		return Record{}, errAmbiguous
	}
	if len(sr.ESearchResult.IDList) != 1 {
		return Record{}, fmt.Errorf("pubmed search requires a unique hit")
	}
	return c.Summary(sr.ESearchResult.IDList[0])
}

func (c *PubMedClient) ByPMID(pmid string) (Record, error) {
	return c.Summary(pmid)
}

func (c *PubMedClient) ByDOI(doi string) (Record, error) {
	return c.byQuery(doi + "[AID]")
}

func (c *PubMedClient) ByPMCID(pmcid string) (Record, error) {
	q := url.Values{"ids": {pmcid}, "format": {"json"}, "tool": {c.Tool}, "email": {c.Email}}
	resp, err := c.HTTP.Get("https://pmc.ncbi.nlm.nih.gov/tools/idconv/api/v1/articles/?" + q.Encode())
	if err != nil {
		return Record{}, err
	}
	defer resp.Body.Close()
	var out struct {
		Records []struct {
			PMCID string
			PMID  json.Number
		}
	}
	if resp.StatusCode != 200 {
		return Record{}, fmt.Errorf("pmc id converter %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Record{}, err
	}
	if len(out.Records) != 1 || !strings.EqualFold(out.Records[0].PMCID, pmcid) || out.Records[0].PMID == "" {
		return Record{}, fmt.Errorf("no PMC to PMID mapping")
	}
	return c.ByPMID(out.Records[0].PMID.String())
}

func (c *PubMedClient) Summary(pmid string) (Record, error) {
	q := url.Values{}
	q.Set("db", "pubmed")
	q.Set("id", pmid)
	q.Set("retmode", "xml")
	q.Set("tool", c.Tool)
	if c.Email != "" {
		q.Set("email", c.Email)
	}
	u := "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/efetch.fcgi?" + q.Encode()
	resp, err := c.HTTP.Get(u)
	if err != nil {
		return Record{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return Record{}, fmt.Errorf("pubmed %d", resp.StatusCode)
	}
	return parsePubmedXML(body, pmid)
}

func parsePubmedXML(data []byte, pmid string) (Record, error) {
	type Author struct {
		LastName       string `xml:"LastName"`
		ForeName       string `xml:"ForeName"`
		CollectiveName string `xml:"CollectiveName"`
	}
	type Article struct {
		ArticleTitle xmlText `xml:"ArticleTitle"`
		Abstract     struct {
			AbstractText []xmlText `xml:"AbstractText"`
		} `xml:"Abstract"`
		Year        string `xml:"ArticleDate>Year"`
		ELocationID []struct {
			EIdType string `xml:"EIdType,attr"`
			Value   string `xml:",chardata"`
		} `xml:"ELocationID"`
		Journal struct {
			IssueYear string `xml:"JournalIssue>PubDate>Year"`
			Title     string `xml:"Title"`
		} `xml:"Journal"`
		AuthorList struct {
			Author []Author `xml:"Author"`
		} `xml:"AuthorList"`
	}
	type Medline struct {
		PMID    string  `xml:"PMID"`
		Article Article `xml:"Article"`
	}
	type pubmedArticleSet struct {
		XMLName xml.Name `xml:"PubmedArticleSet"`
		Items   []struct {
			IDs []struct {
				Type  string `xml:"IdType,attr"`
				Value string `xml:",chardata"`
			} `xml:"PubmedData>ArticleIdList>ArticleId"`
			Medline Medline `xml:"MedlineCitation"`
		} `xml:"PubmedArticle"`
	}
	var set pubmedArticleSet
	if err := xml.Unmarshal(data, &set); err != nil {
		return Record{}, err
	}
	if len(set.Items) == 0 {
		return Record{}, fmt.Errorf("pubmed empty")
	}
	m := set.Items[0].Medline
	if m.PMID != pmid {
		return Record{}, fmt.Errorf("pubmed returned unexpected PMID")
	}
	rec := Record{Source: "pubmed", PMID: m.PMID, Title: strings.TrimSpace(string(m.Article.ArticleTitle)), PublicationTitle: m.Article.Journal.Title, Date: m.Article.Year}
	if rec.Date == "" {
		rec.Date = m.Article.Journal.IssueYear
	}
	var abstract []string
	for _, t := range m.Article.Abstract.AbstractText {
		abstract = append(abstract, string(t))
	}
	rec.AbstractNote = strings.Join(abstract, " ")
	for _, e := range m.Article.ELocationID {
		if e.EIdType == "doi" {
			rec.DOI = strings.TrimSpace(e.Value)
		}
	}
	for _, id := range set.Items[0].IDs {
		switch id.Type {
		case "doi":
			rec.DOI = strings.TrimSpace(id.Value)
		case "pmc":
			rec.PMCID = strings.TrimSpace(id.Value)
		}
	}
	for _, a := range m.Article.AuthorList.Author {
		cr := Creator{CreatorType: "author"}
		if a.CollectiveName != "" {
			cr.LastName = a.CollectiveName
		} else {
			cr.LastName = a.LastName
			cr.FirstName = a.ForeName
			if looksChineseName(cr.LastName + cr.FirstName) {
				cr.LastName = strings.TrimSpace(cr.LastName + cr.FirstName)
				cr.FirstName = ""
			}
		}
		rec.Creators = append(rec.Creators, cr)
	}
	if rec.Title == "" {
		return Record{}, fmt.Errorf("pubmed empty title")
	}
	return rec, nil
}

// PubMed titles can contain inline italics, superscripts and subscripts.
type xmlText string

func (t *xmlText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var b strings.Builder
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch v := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			b.Write(v)
		}
	}
	*t = xmlText(b.String())
	return nil
}
