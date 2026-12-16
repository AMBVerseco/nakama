local nk = require("nakama")

local MAX_CAPACITY = 10
local TICK_RATE = 10
local RESERVATION_TTL_TICKS = 15 * TICK_RATE
local EMPTY_ROOM_TTL_TICKS = 30 * TICK_RATE
local MAX_PASSWORD_ATTEMPTS = 5
local PASSWORD_LOCK_TICKS = 30 * TICK_RATE
local LABEL_PREFIX = "schoolchaos_room_v1:"
local MIN_ROOM_NAME_BYTES = 1
local MAX_ROOM_NAME_BYTES = 64

local function valid_capacity(capacity)
  return type(capacity) == "number" and capacity == math.floor(capacity) and
    capacity >= 1 and capacity <= MAX_CAPACITY
end

local function count_entries(values)
  local count = 0
  for _ in pairs(values) do
    count = count + 1
  end
  return count
end

local function occupied(state)
  local count = count_entries(state.members)
  for session_id in pairs(state.pending) do
    if not state.members[session_id] then
      count = count + 1
    end
  end
  return count
end

local function expire_pending(state, tick)
  for session_id, expires_at in pairs(state.pending) do
    if tick >= expires_at then
      state.pending[session_id] = nil
    end
  end
end

local function user_key(presence)
  if type(presence.user_id) == "string" and presence.user_id ~= "" then
    return presence.user_id
  end
  return presence.session_id or "unknown"
end

local function mark_password_failure(state, key, tick)
  local failure = state.password_failures[key] or { attempts = 0, blocked_until = 0 }
  failure.attempts = failure.attempts + 1
  if failure.attempts >= MAX_PASSWORD_ATTEMPTS then
    failure.attempts = 0
    failure.blocked_until = tick + PASSWORD_LOCK_TICKS
  end
  state.password_failures[key] = failure
end

local function password_allowed(state, presence, metadata, tick)
  if not state.is_private then
    return true
  end

  local key = user_key(presence)
  local failure = state.password_failures[key]
  if failure and tick < failure.blocked_until then
    return false
  end

  local password = type(metadata) == "table" and metadata.password or nil
  if type(password) ~= "string" or #password < 4 or #password > 64 then
    mark_password_failure(state, key, tick)
    return false
  end

  local ok, matches = pcall(nk.bcrypt_compare, state.password_hash, password)
  if not ok or matches ~= true then
    mark_password_failure(state, key, tick)
    return false
  end

  state.password_failures[key] = nil
  return true
end

local function match_init(context, params)
  if type(params) ~= "table" or not valid_capacity(params.capacity) or type(params.is_private) ~= "boolean" then
    error("invalid School Chaos room configuration")
  end

  local password_hash = params.password_hash or ""
  if type(password_hash) ~= "string" or (params.is_private and password_hash == "") or
    (not params.is_private and password_hash ~= "") then
    error("invalid School Chaos room credentials")
  end
  local room_name = params.room_name or "School Chaos Room"
  if type(room_name) ~= "string" or #room_name < MIN_ROOM_NAME_BYTES or
    #room_name > MAX_ROOM_NAME_BYTES or string.find(room_name, "[%c]") then
    error("invalid School Chaos room name")
  end

  local visibility = params.is_private and "private" or "public"
  local state = {
    capacity = params.capacity,
    is_private = params.is_private,
    password_hash = password_hash,
    room_name = room_name,
    members = {},
    pending = {},
    password_failures = {},
    empty_since_tick = 0
  }
  local label = LABEL_PREFIX .. visibility .. ":" .. tostring(params.capacity) .. ":" .. room_name
  return state, TICK_RATE, label
end

local function match_join_attempt(context, dispatcher, tick, state, presence, metadata)
  if type(state) ~= "table" or type(presence) ~= "table" or
    type(presence.session_id) ~= "string" or presence.session_id == "" then
    return state, false
  end

  expire_pending(state, tick)
  if occupied(state) == 0 and state.empty_since_tick ~= nil and
    tick - state.empty_since_tick >= EMPTY_ROOM_TTL_TICKS then
    return nil, false
  end

  local session_id = presence.session_id
  if state.members[session_id] then
    return state, true
  end

  if state.pending[session_id] then
    if not password_allowed(state, presence, metadata, tick) then
      return state, false
    end
    state.pending[session_id] = tick + RESERVATION_TTL_TICKS
    return state, true
  end

  if occupied(state) >= state.capacity then
    return state, false
  end
  if not password_allowed(state, presence, metadata, tick) then
    return state, false
  end

  state.pending[session_id] = tick + RESERVATION_TTL_TICKS
  state.empty_since_tick = nil
  return state, true
end

local function match_join(context, dispatcher, tick, state, presences)
  local rejected = {}
  for _, presence in ipairs(presences) do
    local session_id = presence.session_id
    if type(session_id) ~= "string" or session_id == "" then
      table.insert(rejected, presence)
    elseif not state.members[session_id] then
      local reserved = state.pending[session_id] ~= nil
      state.pending[session_id] = nil
      if reserved or occupied(state) < state.capacity then
        state.members[session_id] = true
      else
        table.insert(rejected, presence)
      end
    end
  end

  if #rejected > 0 then
    dispatcher.match_kick(rejected)
  end
  if occupied(state) == 0 then
    state.empty_since_tick = tick
  else
    state.empty_since_tick = nil
  end
  return state
end

local function match_leave(context, dispatcher, tick, state, presences)
  for _, presence in ipairs(presences) do
    local session_id = presence.session_id
    if session_id then
      state.members[session_id] = nil
      state.pending[session_id] = nil
    end
  end
  if occupied(state) == 0 then
    state.empty_since_tick = tick
  else
    state.empty_since_tick = nil
  end
  return state
end

local function match_loop(context, dispatcher, tick, state, messages)
  expire_pending(state, tick)
  for _, message in ipairs(messages or {}) do
    dispatcher.broadcast_message(message.op_code, message.data, nil, message.sender)
  end

  if occupied(state) == 0 then
    if state.empty_since_tick == nil then
      state.empty_since_tick = tick
    end
    if tick - state.empty_since_tick >= EMPTY_ROOM_TTL_TICKS then
      return nil
    end
  else
    state.empty_since_tick = nil
  end
  return state
end

local function match_terminate(context, dispatcher, tick, state, grace_seconds)
  return state
end

local function match_signal(context, dispatcher, tick, state, data)
  return state, data or ""
end

return {
  match_init = match_init,
  match_join_attempt = match_join_attempt,
  match_join = match_join,
  match_leave = match_leave,
  match_loop = match_loop,
  match_terminate = match_terminate,
  match_signal = match_signal
}
