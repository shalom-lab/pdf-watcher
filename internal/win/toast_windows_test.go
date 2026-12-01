//go:build windows

package win

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestStatusToastEscapesTextAndLink(t *testing.T) {
	const link = `http://127.0.0.1:1234/#token=a&b`
	doc := statusToastXML(`pdf-watcher "ready"`, "文件 & 就绪", link)
	var toast struct {
		XMLName xml.Name `xml:"toast"`
		Launch  string   `xml:"launch,attr"`
	}
	if err := xml.NewDecoder(strings.NewReader(doc)).Decode(&toast); err != nil {
		t.Fatal(err)
	}
	if toast.Launch != link {
		t.Fatalf("toast link changed: %q", toast.Launch)
	}
}
