local nk = require("nakama")

local MODULE_NAME = "schoolchaos_room"
local MIN_CAPACITY = 1
local MAX_CAPACITY = 10
local MIN_PASSWORD_BYTES = 4
local MAX_PASSWORD_BYTES = 64
local MIN_ROOM_NAME_BYTES = 1
local MAX_ROOM_NAME_BYTES = 64
local MAX_PUBLIC_ROOMS = 100
local PUBLIC_LABEL_PREFIX = "schoolchaos_room_v1:public:"
local PUBLIC_LIST_QUERY = "+handler_name:schoolchaos_room +label_string:/\\^schoolchaos_room_v1\\:public\\:[0-9]+\\:.+/"

local function response_ok(value)
  return nk.json_encode(value)
end

local function response_error(code)
  return nk.json_encode({ ok = false, error = code })
end

local function decode_request(payload)
  if type(payload) ~= "string" or #payload == 0 or #payload > 1024 then
    return nil
  end
  local ok, value = pcall(nk.json_decode, payload)
  if not ok or type(value) ~= "table" then
    return nil
  end
  return value
end

local function authorized(context)
  return type(context) == "table" and type(context.user_id) == "string" and context.user_id ~= ""
end

local function normalize_room_name(value)
  if type(value) ~= "string" then
    return nil
  end
  local room_name = string.match(value, "^%s*(.-)%s*$")
  if not room_name or #room_name < MIN_ROOM_NAME_BYTES or #room_name > MAX_ROOM_NAME_BYTES or
    string.find(room_name, "[%c]") then
    return nil
  end
  return room_name
end

local function room_create(context, payload)
  if not authorized(context) then
    return response_error("authentication_required")
  end

  local request = decode_request(payload)
  if not request then
    return response_error("invalid_request")
  end

  local capacity = request.capacity
  if type(capacity) ~= "number" or capacity ~= math.floor(capacity) or
    capacity < MIN_CAPACITY or capacity > MAX_CAPACITY then
    return response_error("invalid_capacity")
  end
  if type(request.is_private) ~= "boolean" then
    return response_error("invalid_visibility")
  end
  local room_name = normalize_room_name(request.name)
  if not room_name then
    return response_error("invalid_room_name")
  end

  local password_hash = ""
  if request.is_private then
    local password = request.password
    if type(password) ~= "string" or #password < MIN_PASSWORD_BYTES or #password > MAX_PASSWORD_BYTES then
      return response_error("invalid_password")
    end
    local hashed, value = pcall(nk.bcrypt_hash, password)
    if not hashed or type(value) ~= "string" or value == "" then
      return response_error("room_create_failed")
    end
    password_hash = value
  end

  local created, room_id = pcall(nk.match_create, MODULE_NAME, {
    capacity = capacity,
    is_private = request.is_private,
    password_hash = password_hash,
    room_name = room_name
  })
  if not created or type(room_id) ~= "string" or room_id == "" then
    return response_error("room_create_failed")
  end

  return response_ok({
    ok = true,
    room_id = room_id,
    name = room_name,
    capacity = capacity,
    is_private = request.is_private
  })
end

local function room_list(context, payload)
  if not authorized(context) then
    return response_error("authentication_required")
  end

  local rooms = {}
  local ok, matches = pcall(nk.match_list, MAX_PUBLIC_ROOMS, true, nil, nil, nil, PUBLIC_LIST_QUERY)
  if not ok or type(matches) ~= "table" then
    return response_error("room_list_failed")
  end

  for _, match in ipairs(matches) do
    if type(match) == "table" and match.authoritative == true and
      match.handler_name == MODULE_NAME and type(match.match_id) == "string" and match.match_id ~= "" and
      type(match.label) == "string" and string.sub(match.label, 1, #PUBLIC_LABEL_PREFIX) == PUBLIC_LABEL_PREFIX then
      local label_suffix = string.sub(match.label, #PUBLIC_LABEL_PREFIX + 1)
      local capacity_text, room_name = string.match(label_suffix, "^(%d+):(.+)$")
      local capacity = tonumber(capacity_text)
      local normalized_name = normalize_room_name(room_name)
      if capacity and capacity >= MIN_CAPACITY and capacity <= MAX_CAPACITY and
        normalized_name then
        table.insert(rooms, {
          room_id = match.match_id,
          name = normalized_name,
          capacity = capacity,
          players = type(match.size) == "number" and match.size or 0
        })
      end
    end
  end

  -- Nakama encodes an empty Lua table as {}, but Unity expects an array here.
  if #rooms == 0 then
    return '{"ok":true,"rooms":[]}'
  end
  return response_ok({ ok = true, rooms = rooms })
end

nk.register_rpc(room_create, "schoolchaos_room_create")
nk.register_rpc(room_list, "schoolchaos_room_list")
