package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/horaciobranciforte/curiosity-chat-api/internal/domain/entity"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/usecase/message"
	"github.com/horaciobranciforte/curiosity-chat-api/internal/ws"
)

// tokenIsUser takes the token for the user ID.
type tokenIsUser struct{}

func (tokenIsUser) Validate(token string) (string, error) { return token, nil }

type oneConversation struct{ message.ConversationRepository }

func (oneConversation) GetByID(_ context.Context, id string) (*entity.Conversation, error) {
	return &entity.Conversation{ID: id, User1ID: "ana", User2ID: "max"}, nil
}

type allRead struct{ message.Repository }

func (allRead) MarkConversationRead(context.Context, string, string) (string, error) {
	return "m1", nil
}
func (allRead) CountTotalUnreadForUser(context.Context, string) (int, error) { return 0, nil }

type friendship struct {
	friends bool
	err     error
}

func (f friendship) AreFriends(context.Context, string, string) (bool, error) {
	return f.friends, f.err
}

// eventsFor returns what "max" hears when "ana" types and reads.
func eventsFor(t *testing.T, friends friendship) []string {
	t.Helper()
	hub := ws.NewHub()
	go hub.Run()
	h := NewWSHandler(hub, nil, oneConversation{}, allRead{}, tokenIsUser{}, zap.NewNop(), []string{"*"}).WithFriendChecker(friends)
	srv := httptest.NewServer(http.HandlerFunc(h.ServeWS))
	t.Cleanup(srv.Close)

	read := func(c *websocket.Conn) string {
		require.NoError(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
		var event struct {
			Type string `json:"type"`
		}
		require.NoError(t, c.ReadJSON(&event))
		return event.Type
	}
	join := func(user string) *websocket.Conn {
		c := dialWS(t, "ws"+strings.TrimPrefix(srv.URL, "http"))
		require.NoError(t, c.WriteJSON(map[string]string{"type": "auth", "token": user}))
		require.Equal(t, "auth_ok", read(c))
		return c
	}
	ana, other := join("ana"), join("max")
	for _, kind := range []string{"typing", "read"} {
		require.NoError(t, ana.WriteJSON(map[string]any{"type": kind, "conversation_id": "c1", "is_typing": true}))
	}
	require.Equal(t, "unread_count_update", read(ana), "reading still counts for oneself")

	// Something the other always gets, to know there is nothing more before it.
	hub.BroadcastJSON("max", map[string]string{"type": "end"})
	var heard []string
	for kind := read(other); kind != "end"; kind = read(other) {
		heard = append(heard, kind)
	}
	return heard
}

func TestFriendsSeeEachOtherTypeAndRead(t *testing.T) {
	assert.Equal(t, []string{"typing", "read_receipt"}, eventsFor(t, friendship{friends: true}))
}

func TestTypingAndReadingAreNotShownOnceTheyAreNotFriends(t *testing.T) {
	assert.Empty(t, eventsFor(t, friendship{}))
}

func TestAnOutageOfUserAPIDoesNotStopTheChat(t *testing.T) {
	assert.Equal(t, []string{"typing", "read_receipt"}, eventsFor(t, friendship{err: errors.New("down")}))
}
