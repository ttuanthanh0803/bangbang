package httpserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func TestHTTPShopQueriesMatchGolden(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	rawVec, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "economy_shop_vectors.json"))
	if err != nil {
		t.Fatalf("ReadFile economy_shop_vectors.json: %v", err)
	}
	var vec struct {
		PublicCatalog struct {
			V          int    `json:"v"`
			Revision   string `json:"revision"`
			TabCount   int    `json:"tab_count"`
			OfferCount int    `json:"offer_count"`
			BoxCount   int    `json:"box_count"`
		} `json:"public_catalog"`
		CosmeticXML struct {
			GT3 string `json:"gt3_head"`
			GT9 string `json:"gt9_head"`
		} `json:"cosmetic_xml"`
	}
	if err := json.Unmarshal(rawVec, &vec); err != nil {
		t.Fatalf("Unmarshal golden: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{
		Catalog: cat,
		Clock:   clock.NewFake(time.Unix(1700000000, 0)),
	})

	// 1. /capi/normalshopquery.php
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/capi/normalshopquery.php", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("normalshopquery status=%d, want 200", rec.Code)
	}
	var pub struct {
		V        int            `json:"v"`
		Revision string         `json:"revision"`
		Tabs     []any          `json:"tabs"`
		Offers   []any          `json:"offers"`
		Boxes    map[string]any `json:"boxes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatalf("Unmarshal normalshopquery body: %v", err)
	}
	if pub.V != vec.PublicCatalog.V ||
		pub.Revision != vec.PublicCatalog.Revision ||
		len(pub.Tabs) != vec.PublicCatalog.TabCount ||
		len(pub.Offers) != vec.PublicCatalog.OfferCount ||
		len(pub.Boxes) != vec.PublicCatalog.BoxCount {
		t.Fatalf("HTTP /capi/normalshopquery.php mismatch: got (v=%d rev=%s tabs=%d offers=%d boxes=%d), want (%d %s %d %d %d)",
			pub.V, pub.Revision, len(pub.Tabs), len(pub.Offers), len(pub.Boxes),
			vec.PublicCatalog.V, vec.PublicCatalog.Revision, vec.PublicCatalog.TabCount, vec.PublicCatalog.OfferCount, vec.PublicCatalog.BoxCount)
	}

	// 2. /goodsshopquery.php?gt=3&st=1&p=0&r=3 & gt=9
	for _, tc := range []struct {
		url      string
		wantHead string
	}{
		{"/goodsshopquery.php?gt=3&st=1&p=0&r=3", vec.CosmeticXML.GT3},
		{"/goodsshopquery.php?gt=9&st=1&p=0&r=3", vec.CosmeticXML.GT9},
	} {
		recXML := httptest.NewRecorder()
		mux.ServeHTTP(recXML, httptest.NewRequest(http.MethodGet, tc.url, nil))
		if recXML.Code != http.StatusOK {
			t.Fatalf("%s status=%d, want 200", tc.url, recXML.Code)
		}
		gotBody := recXML.Body.String()
		if !strings.Contains(gotBody, `goods_id="7`) || !strings.Contains(gotBody, `coin_type="2"`) || !strings.Contains(gotBody, `price1="100"`) {
			t.Fatalf("%s XML missing cosmetic goods rows: %s", tc.url, gotBody)
		}
	}
}
