package mtp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"

	"github.com/RealDoc06/tg-cli/internal/config"
	"github.com/RealDoc06/tg-cli/internal/core"
)

func testStore(t *testing.T) *peerStore {
	t.Helper()
	return loadPeers(filepath.Join(t.TempDir(), "peers.json"))
}

// Chat IDs are what users and agents pass back in, so every kind of peer has
// to survive the trip to an ID and back to an addressable peer.
func TestChatIDsRoundTrip(t *testing.T) {
	s := testStore(t)
	s.learn(tg.Entities{
		Users:    map[int64]*tg.User{7: {ID: 7, AccessHash: 70, FirstName: "Ann"}},
		Chats:    map[int64]*tg.Chat{8: {ID: 8, Title: "Group"}},
		Channels: map[int64]*tg.Channel{9: {ID: 9, AccessHash: 90, Title: "News", Broadcast: true}},
	}, 0)

	cases := []struct {
		peer tg.PeerClass
		id   int64
		want tg.InputPeerClass
		kind core.ChatKind
	}{
		{&tg.PeerUser{UserID: 7}, 7, &tg.InputPeerUser{UserID: 7, AccessHash: 70}, core.KindUser},
		{&tg.PeerChat{ChatID: 8}, -8, &tg.InputPeerChat{ChatID: 8}, core.KindGroup},
		{&tg.PeerChannel{ChannelID: 9}, -1000000000009, &tg.InputPeerChannel{ChannelID: 9, AccessHash: 90}, core.KindChannel},
	}
	for _, c := range cases {
		id := chatIDOf(c.peer)
		if id != c.id {
			t.Errorf("chatIDOf(%v) = %d, want %d", c.peer, id, c.id)
		}
		got, err := s.input(id)
		if err != nil || got.String() != c.want.String() {
			t.Errorf("input(%d) = %v, %v, want %v", id, got, err, c.want)
		}
		if chat, _ := s.chat(id); chat.Kind != c.kind {
			t.Errorf("chat(%d).Kind = %q, want %q", id, chat.Kind, c.kind)
		}
	}
	if _, err := s.input(12345); err == nil {
		t.Error("an unknown chat must not be addressable")
	}
}

// A "min" sighting of a user carries no usable access hash and must not
// erase the one learned before.
func TestMinPeerKeepsAccessHash(t *testing.T) {
	s := testStore(t)
	s.learn(tg.Entities{Users: map[int64]*tg.User{7: {ID: 7, AccessHash: 70, FirstName: "Ann"}}}, 0)
	s.learn(tg.Entities{Users: map[int64]*tg.User{7: {ID: 7, Min: true, FirstName: "Annie"}}}, 0)

	p, _ := s.get(7)
	if p.Hash != 70 || p.Title != "Annie" {
		t.Fatalf("peer = %+v", p)
	}
}

// Sending by title must never reach someone outside the chat list, and an
// exact title wins over titles that merely contain it.
func TestByTitleOnlyMatchesChatList(t *testing.T) {
	s := testStore(t)
	s.learn(tg.Entities{Users: map[int64]*tg.User{
		1: {ID: 1, FirstName: "Sam"},
		2: {ID: 2, FirstName: "Sam", LastName: "Jones"},
		3: {ID: 3, FirstName: "Sam"}, // a stranger from some group
	}}, 0)
	s.markDialog(1)
	s.markDialog(2)

	if got := s.byTitle("sam"); len(got) != 1 || got[0] != 1 {
		t.Errorf(`byTitle("sam") = %v, want [1]`, got)
	}
	if got := s.byTitle("jones"); len(got) != 1 || got[0] != 2 {
		t.Errorf(`byTitle("jones") = %v, want [2]`, got)
	}
	if got := s.byTitle("sa"); len(got) != 2 {
		t.Errorf(`byTitle("sa") = %v, want both chats`, got)
	}
}

// A username that moved to someone else must only reach its new owner.
func TestUsernameHasOneOwner(t *testing.T) {
	s := testStore(t)
	s.learn(tg.Entities{Users: map[int64]*tg.User{7: {ID: 7, FirstName: "Ann", Username: "ann"}}}, 0)
	s.learn(tg.Entities{Users: map[int64]*tg.User{8: {ID: 8, FirstName: "Bob", Username: "Ann"}}}, 0)
	if p, _ := s.get(7); p.Username != "" {
		t.Errorf("the previous owner still has @%s", p.Username)
	}
	if id, ok := s.byUsername("ann"); !ok || id != 8 {
		t.Errorf("byUsername = %d, %v, want 8", id, ok)
	}

	// Bob renames himself, then Ann takes her name back.
	s.learn(tg.Entities{Users: map[int64]*tg.User{8: {ID: 8, FirstName: "Bob", Username: "bob"}}}, 0)
	if id, ok := s.byUsername("ann"); ok {
		t.Errorf("a name nobody has still reaches %d", id)
	}
	s.learn(tg.Entities{Users: map[int64]*tg.User{7: {ID: 7, FirstName: "Ann", Username: "ann"}}}, 0)
	ann, _ := s.byUsername("ann")
	bob, _ := s.byUsername("bob")
	if ann != 7 || bob != 8 {
		t.Errorf("ann = %d, bob = %d, want 7 and 8", ann, bob)
	}
}

// A cache written before usernames had one owner cannot tell whose a shared
// one is: it must be looked up again, and the other names must still work.
func TestLoadDropsSharedUsernames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peers.json")
	old := map[int64]peer{7: {Title: "Ann", Username: "ann"}, 8: {Title: "Bob", Username: "Ann"}, 9: {Title: "Eve", Username: "eve"}, 10: {Title: "No name"}, 11: {Title: "Nor me"}}
	if err := config.WriteJSON(path, old); err != nil {
		t.Fatal(err)
	}
	s := loadPeers(path)
	if id, ok := s.byUsername("ann"); ok {
		t.Errorf("a shared username reaches %d", id)
	}
	if id, _ := s.byUsername("EVE"); id != 9 {
		t.Errorf("byUsername(EVE) = %d, want 9", id)
	}
}

// Every response puts its peers, so that must not slow down with the cache.
func BenchmarkPutKnownPeer(b *testing.B) {
	s := loadPeers(filepath.Join(b.TempDir(), "peers.json"))
	for id := range int64(20_000) {
		s.put(id, peer{Title: "x", Username: fmt.Sprint("user", id)}, false)
	}
	for b.Loop() {
		s.put(7, peer{Title: "x", Username: "user7"}, false)
	}
}

// Whoever sends a file names it, so the name must be harmless to create.
func TestSafeName(t *testing.T) {
	for name, want := range map[string]string{
		"report.pdf": "report.pdf", "../../x.txt": "x.txt", "..": "file_5", "": "file_5", "/": "file_5",
		".zshenv": "_.zshenv", "a\x1b[2J\n.txt": "a_[2J_.txt",
	} {
		if got := safeName(name, "file_5"); got != want {
			t.Errorf("safeName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestPeersPersist(t *testing.T) {
	s := testStore(t)
	s.learn(tg.Entities{Users: map[int64]*tg.User{7: {ID: 7, AccessHash: 70, FirstName: "Ann", Username: "ann"}}}, 0)
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if id, ok := loadPeers(s.path).byUsername("ANN"); !ok || id != 7 {
		t.Fatalf("byUsername after reload = %d, %v", id, ok)
	}
}

// Private chats omit the sender: it is the account for outgoing messages and
// the other person for incoming ones.
func TestMessageAuthorInPrivateChat(t *testing.T) {
	b := &backend{self: core.User{ID: 1, Name: "Me"}, peers: testStore(t)}
	e := tg.Entities{Users: map[int64]*tg.User{7: {ID: 7, FirstName: "Ann"}}}

	in, _ := b.message(&tg.Message{ID: 5, PeerID: &tg.PeerUser{UserID: 7}, Message: "hi"}, e)
	if in.From != "Ann" || in.FromID != 7 || in.ChatID != 7 {
		t.Errorf("incoming = %+v", in)
	}
	out, _ := b.message(&tg.Message{ID: 6, Out: true, PeerID: &tg.PeerUser{UserID: 7}, Message: "yo",
		ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 5}}, e)
	if out.From != "Me" || out.FromID != 1 || out.ReplyTo != 5 {
		t.Errorf("outgoing = %+v", out)
	}
	// Saved Messages: Telegram does not flag the account's own notes as outgoing.
	saved, _ := b.message(&tg.Message{ID: 7, PeerID: &tg.PeerUser{UserID: 1}, FromID: &tg.PeerUser{UserID: 1}}, e)
	if !saved.Out || saved.From != "Me" {
		t.Errorf("saved message = %+v", saved)
	}
	if _, ok := b.message(&tg.MessageEmpty{ID: 9}, e); ok {
		t.Error("empty messages must be skipped")
	}
}

func TestMediaSummary(t *testing.T) {
	voice := &tg.MessageMediaDocument{Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{
		&tg.DocumentAttributeAudio{Voice: true, Duration: 72},
	}}}
	file := &tg.MessageMediaDocument{Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{
		&tg.DocumentAttributeFilename{FileName: "report.pdf"},
	}}}
	// A video sticker carries video attributes too, often listed first.
	videoSticker := &tg.MessageMediaDocument{Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{
		&tg.DocumentAttributeVideo{Duration: 3}, &tg.DocumentAttributeSticker{Alt: "😪"},
	}}}
	cases := map[string]tg.MessageMediaClass{
		"":                 nil,
		"photo":            &tg.MessageMediaPhoto{},
		"voice 1:12":       voice,
		"file: report.pdf": file,
		"sticker 😪":        videoSticker,
	}
	for want, media := range cases {
		if got, _, _ := mediaSummary(media); got != want {
			t.Errorf("mediaSummary(%T) = %q, want %q", media, got, want)
		}
	}
	// A spoiler is not drawn: that would give it away.
	for _, media := range []tg.MessageMediaClass{
		&tg.MessageMediaPhoto{Spoiler: true},
		&tg.MessageMediaDocument{Spoiler: true, Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeVideo{Duration: 3}}}},
	} {
		if _, kind, _ := mediaSummary(media); kind != core.NoPicture {
			t.Errorf("spoiler %T is drawn", media)
		}
	}
}

// Telegram places entities in UTF-16 code units: an emoji before a link
// takes two of them, and a range past the text must not panic.
func TestTextLinks(t *testing.T) {
	text := "🔥 -40% ➡ BUY HERE"
	links := textLinks(text, []tg.MessageEntityClass{
		&tg.MessageEntityBold{Offset: 0, Length: 2},
		&tg.MessageEntityTextURL{Offset: 10, Length: 8, URL: "https://amzn.example/x"},
		&tg.MessageEntityTextURL{Offset: 15, Length: 50, URL: "https://past.example"},
		&tg.MessageEntityTextURL{Offset: -1, Length: 3, URL: "https://before.example"},
	})
	want := []core.Link{
		{Text: "BUY HERE", URL: "https://amzn.example/x"},
		{Text: "ERE", URL: "https://past.example"},
		{Text: "🔥", URL: "https://before.example"}, // the two units left of a range starting before the text
	}
	if !slices.Equal(links, want) {
		t.Fatalf("textLinks = %+v, want %+v", links, want)
	}
}

// fakeSearch answers searches from canned pages and records each request.
type fakeSearch struct {
	pages  []tg.MessagesMessagesClass
	global []tg.MessagesSearchGlobalRequest
	inChat []tg.MessagesSearchRequest
}

func (f *fakeSearch) Invoke(_ context.Context, in bin.Encoder, out bin.Decoder) error {
	switch req := in.(type) {
	case *tg.MessagesSearchGlobalRequest:
		f.global = append(f.global, *req)
	case *tg.MessagesSearchRequest:
		f.inChat = append(f.inChat, *req)
	default:
		return fmt.Errorf("unexpected request %T", in)
	}
	if len(f.pages) == 0 {
		return errors.New("asked for a page past the end")
	}
	var buf bin.Buffer
	box := tg.MessagesMessagesBox{Messages: f.pages[0]}
	f.pages = f.pages[1:]
	if err := box.Encode(&buf); err != nil {
		return err
	}
	return out.Decode(&buf)
}

// channelPost is message id of channel 50, n minutes after the epoch.
func channelPost(id, n int) tg.MessageClass {
	return &tg.Message{ID: id, PeerID: &tg.PeerChannel{ChannelID: 50}, Date: n * 60, Message: "deal"}
}

// Global search moves on with the (rate, peer, ID) cursor of the previous
// page, and stops once it has the count Telegram gave.
func TestSearchGlobalPages(t *testing.T) {
	channel := []tg.ChatClass{&tg.Channel{ID: 50, AccessHash: 500, Title: "Deals", Broadcast: true, Photo: &tg.ChatPhotoEmpty{}}}
	fake := &fakeSearch{pages: []tg.MessagesMessagesClass{
		&tg.MessagesMessagesSlice{Count: 5, NextRate: 77, Messages: []tg.MessageClass{channelPost(9, 9), channelPost(8, 8)}, Chats: channel},
		&tg.MessagesMessagesSlice{Count: 5, NextRate: 66, Messages: []tg.MessageClass{channelPost(7, 7), channelPost(6, 6)}, Chats: channel},
		&tg.MessagesMessagesSlice{Count: 6, Messages: []tg.MessageClass{channelPost(5, 5)}, Chats: channel},
		&tg.MessagesMessagesSlice{Count: 6, Messages: []tg.MessageClass{channelPost(4, 4)}, Chats: channel},
	}}
	b := &backend{api: tg.NewClient(fake), peers: testStore(t)}

	since, until := time.Unix(1000, 0), time.Unix(2000, 0)
	msgs, err := b.Search(context.Background(), core.SearchQuery{Text: "deal", Limit: 101, Kind: core.KindChannel, Since: since, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []int{4, 5, 6, 7, 8, 9}) || msgs[0].Chat != "Deals" {
		t.Fatalf("messages = %v, chat %q", ids, msgs[0].Chat)
	}
	if len(fake.global) != 4 {
		t.Fatalf("%d requests, want 4", len(fake.global))
	}
	// Without a next rate, the date of the last message stands in.
	if fake.global[3].OffsetRate != 5*60 || fake.global[3].OffsetID != 5 {
		t.Errorf("fourth request cursor = rate %d, ID %d", fake.global[3].OffsetRate, fake.global[3].OffsetID)
	}
	// Telegram's bounds leave their own second out.
	if first := fake.global[0]; first.MinDate != 999 || first.MaxDate != 2001 {
		t.Errorf("date bounds = %d, %d", first.MinDate, first.MaxDate)
	}
	second := fake.global[1]
	peer, ok := second.OffsetPeer.(*tg.InputPeerChannel)
	if second.OffsetRate != 77 || second.OffsetID != 8 || !ok || peer.ChannelID != 50 || peer.AccessHash != 500 {
		t.Errorf("second request cursor = rate %d, ID %d, peer %+v", second.OffsetRate, second.OffsetID, second.OffsetPeer)
	}
	if !second.BroadcastsOnly || second.Limit != 99 {
		t.Errorf("second request = broadcasts only %v, limit %d", second.BroadcastsOnly, second.Limit)
	}
}

// Search in one chat stops when Telegram repeats a page, without taking its
// messages twice, and when it has handed over the exact count it gave.
func TestSearchInChatStops(t *testing.T) {
	chats := []tg.ChatClass{&tg.Channel{ID: 50, AccessHash: 500, Title: "Deals", Broadcast: true, Photo: &tg.ChatPhotoEmpty{}}}
	page := &tg.MessagesChannelMessages{Count: 9, Messages: []tg.MessageClass{channelPost(4, 4), channelPost(3, 3)}, Chats: chats}
	for _, c := range []struct {
		name     string
		pages    []tg.MessagesMessagesClass
		requests int
	}{
		{"repeated page", []tg.MessagesMessagesClass{page, page}, 2},
		{"count reached", []tg.MessagesMessagesClass{&tg.MessagesChannelMessages{Count: 2, Messages: page.Messages, Chats: chats}}, 1},
	} {
		fake := &fakeSearch{pages: c.pages}
		b := &backend{api: tg.NewClient(fake), peers: testStore(t)}
		b.peers.learn(tg.EntitiesFrom(nil, chats), 0)

		msgs, err := b.Search(context.Background(), core.SearchQuery{Text: "deal", ChatID: channelChatID(50), Limit: 300})
		if err != nil {
			t.Fatal(err)
		}
		if len(fake.inChat) != c.requests || len(msgs) != 2 {
			t.Errorf("%s: %d requests, %d messages", c.name, len(fake.inChat), len(msgs))
		}
	}
}
