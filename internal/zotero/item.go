package zotero

import (
	"encoding/json"
	"net/http"
	"net/url"

	"pdf-watcher/internal/meta"
)

type ItemData struct {
	meta.Record
	ItemType, ParentItem, Filename, MD5 string
	Deleted                             int
}

func (c *Client) Item(key string) (*ItemData, error) {
	req, err := http.NewRequest("GET", c.BaseURL+"/users/0/items/"+url.PathEscape(key), nil)
	if err != nil {
		return nil, err
	}
	c.setCommonHeaders(req, false)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, &WriteError{Status: resp.StatusCode}
	}
	var item struct{ Data ItemData }
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	return &item.Data, nil
}
