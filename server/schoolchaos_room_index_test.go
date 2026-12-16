package server

import (
	"context"
	"sort"
	"testing"

	"github.com/blugelabs/bluge"
)

// Exercise the same keyword fields used by the authoritative match registry.
func TestSchoolChaosPublicRoomQueryAgainstMatchIndex(t *testing.T) {
	writer, err := bluge.OpenWriter(bluge.InMemoryOnlyConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	rooms := []struct{ id, handler, label string }{
		{"public-ascii", "schoolchaos_room", "schoolchaos_room_v1:public:2:Study Crew"},
		{"public-arabic", "schoolchaos_room", "schoolchaos_room_v1:public:4:فريق الدراسة"},
		{"public-mixed", "schoolchaos_room", "schoolchaos_room_v1:public:10:الفصل 2 - فريق النخبة"},
		{"private-ascii", "schoolchaos_room", "schoolchaos_room_v1:private:3:Private Club"},
		{"private-arabic", "schoolchaos_room", "schoolchaos_room_v1:private:2:غرفة خاصة"},
		{"wrong-handler", "other_module", "schoolchaos_room_v1:public:2:Not This Handler"},
		{"empty-name", "schoolchaos_room", "schoolchaos_room_v1:public:2:"},
	}
	for _, room := range rooms {
		doc := bluge.NewDocument(room.id).
			AddField(bluge.NewKeywordField("label_string", room.label).StoreValue()).
			AddField(bluge.NewKeywordField("handler_name", room.handler).StoreValue())
		if err := writer.Update(doc.ID(), doc); err != nil {
			t.Fatal(err)
		}
	}
	query, err := ParseQueryString(schoolChaosPublicRoomListQuery)
	if err != nil {
		t.Fatalf("parse public-room query: %v", err)
	}
	reader, err := writer.Reader()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	iter, err := reader.Search(context.Background(), bluge.NewTopNSearch(20, query))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		hit, err := iter.Next()
		if err != nil {
			t.Fatal(err)
		}
		if hit == nil {
			break
		}
		if err := hit.VisitStoredFields(func(field string, value []byte) bool {
			if field == "_id" {
				got = append(got, string(value))
			}
			return true
		}); err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(got)
	want := []string{"public-arabic", "public-ascii", "public-mixed"}
	if len(got) != len(want) {
		t.Fatalf("public-room query matched %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("public-room query matched %v, want %v", got, want)
		}
	}
}
