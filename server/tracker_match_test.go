package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/heroiclabs/nakama-common/api"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const roomTestUserID = "00000000-0000-4000-8000-000000000001"
const schoolChaosPublicRoomListQuery = "+handler_name:schoolchaos_room +label_string:/\\^schoolchaos_room_v1\\:public\\:[0-9]+\\:.+/"

const roomLuaTestHarness = `
local nk = require("nakama")
local room = require("schoolchaos_room")
local last_create = nil
local listed_calls = {}

local function test_room_install_mocks(ctx, payload)
  last_create = nil
  listed_calls = {}
  nk.match_create = function(module_name, params)
    last_create = { module = module_name, params = params }
    return "test-room-id"
  end
  nk.match_list = function(limit, authoritative, label, min_size, max_size, query)
    table.insert(listed_calls, { limit = limit, authoritative = authoritative, label = label, query = query })
    if query == "+handler_name:schoolchaos_room +label_string:/\\^schoolchaos_room_v1\\:public\\:[0-9]+\\:.+/" then
      return {
        { match_id = "public-room-2", authoritative = true, handler_name = "schoolchaos_room", label = "schoolchaos_room_v1:public:2:Study Crew", size = 1 },
        { match_id = "public-full-room", authoritative = true, handler_name = "schoolchaos_room", label = "schoolchaos_room_v1:public:3:Math Club", size = 3 },
        { match_id = "private-room", authoritative = true, handler_name = "schoolchaos_room", label = "schoolchaos_room_v1:private:3:Private Club", size = 1 },
        { match_id = "wrong-handler", authoritative = true, handler_name = "other", label = "schoolchaos_room_v1:public:2:Other", size = 1 },
        { match_id = "wrong-label", authoritative = true, handler_name = "schoolchaos_room", label = "schoolchaos_room_v1:public:bad:Invalid", size = 1 }
      }
    end
    return {}
  end
  return nk.json_encode({ ok = true })
end
nk.register_rpc(test_room_install_mocks, "test_room_install_mocks")

local function test_room_get_create(ctx, payload)
  return nk.json_encode({ called = last_create ~= nil, value = last_create })
end
nk.register_rpc(test_room_get_create, "test_room_get_create")

local function test_room_get_list_labels(ctx, payload)
  return nk.json_encode(listed_calls)
end
nk.register_rpc(test_room_get_list_labels, "test_room_get_list_labels")

local function test_room_admit(ctx, payload)
  local request = nk.json_decode(payload)
  local is_private = request.is_private == true
  local secret = request.secret or "correct-pass"
  local password_hash = is_private and nk.bcrypt_hash(secret) or ""
  local state, tick_rate, label = room.match_init(ctx, {
    capacity = request.capacity,
    is_private = is_private,
    password_hash = password_hash,
    room_name = request.room_name or "Test Room"
  })
  local accepted = {}
  for i = 1, request.attempts do
    local supplied = request.password
    if type(request.passwords) == "table" then
      supplied = request.passwords[i]
    end
    local metadata = {}
    if type(supplied) == "string" then
      metadata.password = supplied
    end
    local user_id = request.same_user == true and "same-user" or ("user-" .. tostring(i))
    local presence = { user_id = user_id, session_id = "session-" .. tostring(i), username = "test" }
    state, accepted[i] = room.match_join_attempt(ctx, {}, request.tick or 0, state, presence, metadata)
  end
  return nk.json_encode({ accepted = accepted, label = label, tick_rate = tick_rate })
end
nk.register_rpc(test_room_admit, "test_room_admit")

local function test_room_late_join(ctx, payload)
  local state = room.match_init(ctx, { capacity = 1, is_private = false, password_hash = "" })
  local late = { user_id = "user-late", session_id = "session-late", username = "late" }
  local current = { user_id = "user-current", session_id = "session-current", username = "current" }
  local metadata = {}
  local first
  state, first = room.match_join_attempt(ctx, {}, 0, state, late, metadata)
  local kicked = {}
  local dispatcher = {
    match_kick = function(presences)
      for _, presence in ipairs(presences) do table.insert(kicked, presence.session_id) end
    end,
    broadcast_message = function() end
  }
  state = room.match_loop(ctx, dispatcher, 160, state, {})
  local second
  state, second = room.match_join_attempt(ctx, {}, 160, state, current, metadata)
  state = room.match_join(ctx, dispatcher, 160, state, { late, current })
  local members = 0
  for _ in pairs(state.members) do members = members + 1 end
  return nk.json_encode({ first = first, second = second, kicked = kicked, members = members })
end
nk.register_rpc(test_room_late_join, "test_room_late_join")

local function test_room_ttl_boundaries(ctx, payload)
  local dispatcher = { match_kick = function() end, broadcast_message = function() end }
  local a = { user_id = "user-a", session_id = "session-a" }
  local b = { user_id = "user-b", session_id = "session-b" }
  local reserved = room.match_init(ctx, { capacity = 1, is_private = false, password_hash = "" })
  local first, before_expiry, at_expiry
  reserved, first = room.match_join_attempt(ctx, dispatcher, 0, reserved, a, {})
  reserved, before_expiry = room.match_join_attempt(ctx, dispatcher, 149, reserved, b, {})
  reserved, at_expiry = room.match_join_attempt(ctx, dispatcher, 150, reserved, b, {})

  local empty = room.match_init(ctx, { capacity = 1, is_private = false, password_hash = "" })
  empty = room.match_loop(ctx, dispatcher, 299, empty, {})
  local alive_before_close = empty ~= nil
  empty = room.match_loop(ctx, dispatcher, 300, empty, {})

  local private = room.match_init(ctx, {
    capacity = 2, is_private = true, password_hash = nk.bcrypt_hash("correct-pass")
  })
  private.members["existing-session"] = true
  for i = 1, 5 do
    private = room.match_join_attempt(ctx, dispatcher, 0, private, a, { password = "wrong-pass" })
  end
  local locked, unlocked
  private, locked = room.match_join_attempt(ctx, dispatcher, 299, private, a, { password = "correct-pass" })
  private, unlocked = room.match_join_attempt(ctx, dispatcher, 300, private, a, { password = "correct-pass" })
  return nk.json_encode({ first = first, before_expiry = before_expiry, at_expiry = at_expiry,
    alive_before_close = alive_before_close, closed_at_boundary = empty == nil,
    locked = locked, unlocked = unlocked })
end
nk.register_rpc(test_room_ttl_boundaries, "test_room_ttl_boundaries")

local function test_room_broadcast(ctx, payload)
  local state = room.match_init(ctx, { capacity = 10, is_private = false, password_hash = "" })
  local sent = {}
  local sender = { user_id = "sender", session_id = "sender-session", username = "sender" }
  local dispatcher = {
    match_kick = function() end,
    broadcast_message = function(op_code, data, presences, message_sender)
      sent = { op_code = op_code, data = data, sender_id = message_sender.user_id }
    end
  }
  room.match_loop(ctx, dispatcher, 1, state, {
    { op_code = 701, data = "pose-packet", sender = sender }
  })
  return nk.json_encode(sent)
end
nk.register_rpc(test_room_broadcast, "test_room_broadcast")
`

func newSchoolChaosRoomRuntime(t *testing.T) *schoolChaosLuaTestRuntime {
	t.Helper()
	return newSchoolChaosLuaTestRuntime(t)
}

func callSchoolChaosRoomRPC(t *testing.T, runtime *schoolChaosLuaTestRuntime, rpcID, payload string) string {
	t.Helper()
	return runtime.callRPC(t, rpcID, payload)
}

func TestSchoolChaosPublicRoomListQueryParses(t *testing.T) {
	if _, err := ParseQueryString(schoolChaosPublicRoomListQuery); err != nil {
		t.Fatalf("public room-list query failed to parse: %v", err)
	}
}

func TestSchoolChaosRoomCapacityAndConcurrentReservations(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)

	for _, test := range []struct {
		name     string
		capacity int
		attempts int
		want     int
	}{
		{name: "capacity one rejects a second pending join", capacity: 1, attempts: 2, want: 1},
		{name: "capacity ten rejects the eleventh pending join", capacity: 10, attempts: 11, want: 10},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload, _ := json.Marshal(map[string]any{
				"capacity": test.capacity, "attempts": test.attempts, "is_private": false,
			})
			response := callSchoolChaosRoomRPC(t, runtime, "test_room_admit", string(payload))
			var result struct {
				Accepted []bool `json:"accepted"`
				Label    string `json:"label"`
				TickRate int    `json:"tick_rate"`
			}
			if err := json.Unmarshal([]byte(response), &result); err != nil {
				t.Fatalf("decode admission result %q: %v", response, err)
			}
			if len(result.Accepted) != test.attempts {
				t.Fatalf("accepted result count=%d, want %d", len(result.Accepted), test.attempts)
			}
			for i := range result.Accepted {
				wantAccepted := i < test.want
				if result.Accepted[i] != wantAccepted {
					t.Fatalf("pending attempt %d accepted=%v, want %v", i+1, result.Accepted[i], wantAccepted)
				}
			}
			if result.TickRate != 10 {
				t.Fatalf("room tick rate=%d, want 10", result.TickRate)
			}
			expectedLabel := fmt.Sprintf("schoolchaos_room_v1:public:%d:Test Room", test.capacity)
			if result.Label != expectedLabel {
				t.Fatalf("room label=%q, want %q", result.Label, expectedLabel)
			}
		})
	}
}

func TestSchoolChaosPrivateRoomPasswordRequiredAndVerified(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)
	payload := `{"capacity":3,"attempts":3,"is_private":true,"secret":"correct-pass","passwords":["wrong-pass","correct-pass"]}`
	response := callSchoolChaosRoomRPC(t, runtime, "test_room_admit", payload)
	var result struct {
		Accepted []bool `json:"accepted"`
		Label    string `json:"label"`
	}
	if err := json.Unmarshal([]byte(response), &result); err != nil {
		t.Fatalf("decode password admission result %q: %v", response, err)
	}
	if len(result.Accepted) != 3 || result.Accepted[0] || !result.Accepted[1] || result.Accepted[2] {
		t.Fatalf("password admission results=%v, want [false true false] (including missing password)", result.Accepted)
	}
	if strings.Contains(result.Label, "correct-pass") || strings.Contains(result.Label, "$2") {
		t.Fatalf("private room label exposes password material: %q", result.Label)
	}
}

func TestSchoolChaosRoomLateJoinCannotExceedCapacity(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)
	response := callSchoolChaosRoomRPC(t, runtime, "test_room_late_join", "{}")
	var result struct {
		First   bool     `json:"first"`
		Second  bool     `json:"second"`
		Kicked  []string `json:"kicked"`
		Members int      `json:"members"`
	}
	if err := json.Unmarshal([]byte(response), &result); err != nil {
		t.Fatalf("decode late-join result %q: %v", response, err)
	}
	if !result.First || !result.Second || len(result.Kicked) != 1 || result.Kicked[0] != "session-late" || result.Members != 1 {
		t.Fatalf("late join outcome=%+v, want the expired reservation kicked and exactly one member", result)
	}
}

func TestSchoolChaosRoomTTLBoundaries(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)
	response := callSchoolChaosRoomRPC(t, runtime, "test_room_ttl_boundaries", "{}")
	var got struct {
		First            bool `json:"first"`
		BeforeExpiry     bool `json:"before_expiry"`
		AtExpiry         bool `json:"at_expiry"`
		AliveBeforeClose bool `json:"alive_before_close"`
		ClosedAtBoundary bool `json:"closed_at_boundary"`
		Locked           bool `json:"locked"`
		Unlocked         bool `json:"unlocked"`
	}
	if err := json.Unmarshal([]byte(response), &got); err != nil {
		t.Fatalf("decode TTL boundary result %q: %v", response, err)
	}
	if !got.First || got.BeforeExpiry || !got.AtExpiry || !got.AliveBeforeClose || !got.ClosedAtBoundary || got.Locked || !got.Unlocked {
		t.Fatalf("unexpected TTL boundary result: %+v", got)
	}
}

func TestSchoolChaosEmptyPublicListIsJSONArray(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)
	response := callSchoolChaosRoomRPC(t, runtime, "schoolchaos_room_list", "{}")
	var got struct {
		OK    bool              `json:"ok"`
		Rooms []json.RawMessage `json:"rooms"`
	}
	if err := json.Unmarshal([]byte(response), &got); err != nil || !got.OK || got.Rooms == nil || len(got.Rooms) != 0 {
		t.Fatalf("expected an empty JSON array, got %q (err=%v)", response, err)
	}
}

func TestSchoolChaosRoomCreateAndPublicLobbyRPCs(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)
	callSchoolChaosRoomRPC(t, runtime, "test_room_install_mocks", "{}")

	for _, capacity := range []int{0, 11} {
		payload, _ := json.Marshal(map[string]any{"capacity": capacity, "is_private": false, "name": "Invalid"})
		response := callSchoolChaosRoomRPC(t, runtime, "schoolchaos_room_create", string(payload))
		var result map[string]any
		if err := json.Unmarshal([]byte(response), &result); err != nil {
			t.Fatalf("decode invalid-capacity response %q: %v", response, err)
		}
		if result["ok"] != false || result["error"] != "invalid_capacity" {
			t.Fatalf("capacity %d response=%v, want invalid_capacity", capacity, result)
		}
	}
	created := callSchoolChaosRoomRPC(t, runtime, "test_room_get_create", "{}")
	var noCreate struct {
		Called bool `json:"called"`
	}
	if err := json.Unmarshal([]byte(created), &noCreate); err != nil || noCreate.Called {
		t.Fatalf("invalid capacity unexpectedly created a room: %q (err=%v)", created, err)
	}

	for _, name := range []string{"", strings.Repeat("x", 65), "bad\nname"} {
		payload, _ := json.Marshal(map[string]any{"capacity": 3, "is_private": false, "name": name})
		response := callSchoolChaosRoomRPC(t, runtime, "schoolchaos_room_create", string(payload))
		var result map[string]any
		if err := json.Unmarshal([]byte(response), &result); err != nil {
			t.Fatalf("decode invalid-name response %q: %v", response, err)
		}
		if result["ok"] != false || result["error"] != "invalid_room_name" {
			t.Fatalf("room name %q response=%v, want invalid_room_name", name, result)
		}
	}

	secret := "school-pass-123"
	payload, _ := json.Marshal(map[string]any{"capacity": 10, "is_private": true, "password": secret, "name": "Private Study"})
	response := callSchoolChaosRoomRPC(t, runtime, "schoolchaos_room_create", string(payload))
	if strings.Contains(response, secret) || strings.Contains(response, "$2") {
		t.Fatalf("room-create response exposes password material: %q", response)
	}
	var createdResponse struct {
		OK       bool   `json:"ok"`
		RoomID   string `json:"room_id"`
		Name     string `json:"name"`
		Capacity int    `json:"capacity"`
		Private  bool   `json:"is_private"`
	}
	if err := json.Unmarshal([]byte(response), &createdResponse); err != nil {
		t.Fatalf("decode private create response %q: %v", response, err)
	}
	if !createdResponse.OK || createdResponse.RoomID != "test-room-id" || createdResponse.Name != "Private Study" ||
		createdResponse.Capacity != 10 || !createdResponse.Private {
		t.Fatalf("private create response=%+v", createdResponse)
	}
	captured := callSchoolChaosRoomRPC(t, runtime, "test_room_get_create", "{}")
	var createCall struct {
		Called bool `json:"called"`
		Value  struct {
			Module string `json:"module"`
			Params struct {
				Capacity     int    `json:"capacity"`
				IsPrivate    bool   `json:"is_private"`
				PasswordHash string `json:"password_hash"`
				RoomName     string `json:"room_name"`
			} `json:"params"`
		} `json:"value"`
	}
	if err := json.Unmarshal([]byte(captured), &createCall); err != nil {
		t.Fatalf("decode captured match-create call %q: %v", captured, err)
	}
	if !createCall.Called || createCall.Value.Module != "schoolchaos_room" || createCall.Value.Params.Capacity != 10 ||
		!createCall.Value.Params.IsPrivate || createCall.Value.Params.PasswordHash == "" || createCall.Value.Params.PasswordHash == secret {
		t.Fatalf("match-create parameters do not contain a private hashed room configuration: %+v", createCall)
	}
	if createCall.Value.Params.RoomName != "Private Study" {
		t.Fatalf("match-create parameters lost room name: %+v", createCall.Value.Params)
	}

	listResponse := callSchoolChaosRoomRPC(t, runtime, "schoolchaos_room_list", "{}")
	var listed struct {
		OK    bool `json:"ok"`
		Rooms []struct {
			RoomID   string `json:"room_id"`
			Name     string `json:"name"`
			Capacity int    `json:"capacity"`
			Players  int    `json:"players"`
		} `json:"rooms"`
	}
	if err := json.Unmarshal([]byte(listResponse), &listed); err != nil {
		t.Fatalf("decode public-room list %q: %v", listResponse, err)
	}
	if !listed.OK || len(listed.Rooms) != 2 || listed.Rooms[0].RoomID != "public-room-2" ||
		listed.Rooms[0].Name != "Study Crew" || listed.Rooms[0].Capacity != 2 || listed.Rooms[0].Players != 1 ||
		listed.Rooms[1].RoomID != "public-full-room" || listed.Rooms[1].Name != "Math Club" ||
		listed.Rooms[1].Capacity != 3 || listed.Rooms[1].Players != 3 {
		t.Fatalf("public-room list=%+v, want only validated public room", listed)
	}
	labelsResponse := callSchoolChaosRoomRPC(t, runtime, "test_room_get_list_labels", "{}")
	var listCalls []struct {
		Limit         int     `json:"limit"`
		Authoritative bool    `json:"authoritative"`
		Label         *string `json:"label"`
		Query         string  `json:"query"`
	}
	if err := json.Unmarshal([]byte(labelsResponse), &listCalls); err != nil {
		t.Fatalf("decode match-list calls %q: %v", labelsResponse, err)
	}
	if len(listCalls) != 1 || listCalls[0].Limit != 100 || !listCalls[0].Authoritative ||
		listCalls[0].Label != nil || listCalls[0].Query != schoolChaosPublicRoomListQuery {
		t.Fatalf("public lobby match-list query=%+v, want a bounded filtered public-only query", listCalls)
	}
}

func TestSchoolChaosRoomMessagesRemainRelayed(t *testing.T) {
	runtime := newSchoolChaosRoomRuntime(t)
	response := callSchoolChaosRoomRPC(t, runtime, "test_room_broadcast", "{}")
	var sent struct {
		OpCode   int    `json:"op_code"`
		Data     string `json:"data"`
		SenderID string `json:"sender_id"`
	}
	if err := json.Unmarshal([]byte(response), &sent); err != nil {
		t.Fatalf("decode broadcast result %q: %v", response, err)
	}
	if sent.OpCode != 701 || sent.Data != "pose-packet" || sent.SenderID != "sender" {
		t.Fatalf("broadcast result=%+v, want existing gameplay packet 701 relayed with its sender", sent)
	}
}

func TestPrivateSchoolChaosRoomsAreHiddenFromMatchList(t *testing.T) {
	private := &api.Match{
		MatchId:       "private-room-id",
		Authoritative: true,
		Label:         wrapperspb.String(schoolChaosPrivateRoomLabelPrefix + "10:Private Club"),
	}
	public := &api.Match{
		MatchId:       "public-room-id",
		Authoritative: true,
		Label:         wrapperspb.String("schoolchaos_room_v1:public:10:Study Crew"),
	}
	unrelated := &api.Match{
		MatchId:       "unrelated-room-id",
		Authoritative: true,
		Label:         wrapperspb.String("another-module:private"),
	}
	visible := filterPrivateSchoolChaosRooms([]*api.Match{private, public, unrelated, nil})
	if len(visible) != 3 || visible[0] != public || visible[1] != unrelated || visible[2] != nil {
		t.Fatalf("visible match list=%v, want private School Chaos room omitted and other results preserved", visible)
	}
}
