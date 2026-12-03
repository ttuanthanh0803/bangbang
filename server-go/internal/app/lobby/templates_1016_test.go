package lobby

import (
	"path/filepath"
	"testing"

	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func TestBuildS1016FrameQueryURL(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}

	profile := sqlcdb.Profile{
		ProfileID:      1001,
		Name:           "tester",
		CharUuid:       "uuid-1001",
		Sex:            1,
		Level:          5,
		Gold:           111,
		Silver:         222,
		Voucher:        333,
		Honor:          444,
		Crystal:        555,
		PresentPoint:   666,
		InventorySlots: 45,
	}

	cases := []struct {
		name     string
		queryURL string
	}{
		{name: "empty default", queryURL: ""},
		{name: "public capi url", queryURL: "https://bangbang.ttuanthanh.tech/capi"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frame, err := BuildS1016Frame(cat, LobbySnapshot{
				Profile:  profile,
				QueryURL: tc.queryURL,
				NowUnix:  1700000000,
			})
			if err != nil {
				t.Fatalf("BuildS1016Frame: %v", err)
			}
			if len(frame) < protocol.HeaderSize+126 {
				t.Fatalf("frame too short: %d", len(frame))
			}
			body := frame[protocol.HeaderSize:]
			rd := protocol.NewReader(body[126:])
			gotName, err := rd.ReadPString()
			if err != nil {
				t.Fatalf("ReadPString name: %v", err)
			}
			gotUUID, err := rd.ReadPString()
			if err != nil {
				t.Fatalf("ReadPString uuid: %v", err)
			}
			if gotName != profile.Name || gotUUID != profile.CharUuid {
				t.Fatalf("name/uuid = (%q, %q), want (%q, %q)", gotName, gotUUID, profile.Name, profile.CharUuid)
			}
			for i, want := range []int32{111, 222, 333, 444, 555, 666} {
				gotCur, err := rd.ReadI32()
				if err != nil {
					t.Fatalf("ReadI32 currency[%d]: %v", i, err)
				}
				if gotCur != want {
					t.Fatalf("currency[%d] = %d, want %d", i, gotCur, want)
				}
			}
			gotQueryURL, err := rd.ReadPString()
			if err != nil {
				t.Fatalf("ReadPString queryUrl: %v", err)
			}
			if gotQueryURL != tc.queryURL {
				t.Fatalf("queryUrl = %q, want %q", gotQueryURL, tc.queryURL)
			}
			technoCnt, err := rd.ReadU16()
			if err != nil {
				t.Fatalf("ReadU16 techno count: %v", err)
			}
			if technoCnt != 128 {
				t.Fatalf("technoCnt = %d, want 128", technoCnt)
			}
		})
	}
}
