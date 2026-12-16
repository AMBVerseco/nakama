package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	lua "github.com/heroiclabs/nakama/v3/internal/gopher-lua"
	"golang.org/x/crypto/bcrypt"
)

// schoolChaosLuaTestRuntime runs the production Lua files in an in-process VM.
// The Nakama APIs are mocked so the focused room tests do not require PostgreSQL;
// bcrypt uses the real library algorithm to exercise password hashes and comparisons.
type schoolChaosLuaTestRuntime struct {
	state *lua.LState
	rpcs  map[string]*lua.LFunction
}

func newSchoolChaosLuaTestRuntime(t *testing.T) *schoolChaosLuaTestRuntime {
	t.Helper()

	state := lua.NewState()
	t.Cleanup(func() { state.Close() })

	runtime := &schoolChaosLuaTestRuntime{state: state, rpcs: make(map[string]*lua.LFunction)}
	nk := state.NewTable()
	nk.RawSetString("register_rpc", state.NewFunction(func(l *lua.LState) int {
		handler := l.CheckFunction(1)
		name := l.CheckString(2)
		runtime.rpcs[name] = handler
		return 0
	}))
	nk.RawSetString("json_decode", state.NewFunction(func(l *lua.LState) int {
		var value interface{}
		if err := json.Unmarshal([]byte(l.CheckString(1)), &value); err != nil {
			l.RaiseError("invalid test JSON: %v", err)
			return 0
		}
		l.Push(jsonValueToLua(l, value))
		return 1
	}))
	nk.RawSetString("json_encode", state.NewFunction(func(l *lua.LState) int {
		encoded, err := json.Marshal(luaValueToJSON(l.Get(1)))
		if err != nil {
			l.RaiseError("encode test JSON: %v", err)
			return 0
		}
		l.Push(lua.LString(string(encoded)))
		return 1
	}))
	nk.RawSetString("bcrypt_hash", state.NewFunction(func(l *lua.LState) int {
		hash, err := bcrypt.GenerateFromPassword([]byte(l.CheckString(1)), bcrypt.DefaultCost)
		if err != nil {
			l.RaiseError("bcrypt hash: %v", err)
			return 0
		}
		l.Push(lua.LString(string(hash)))
		return 1
	}))
	nk.RawSetString("bcrypt_compare", state.NewFunction(func(l *lua.LState) int {
		err := bcrypt.CompareHashAndPassword([]byte(l.CheckString(1)), []byte(l.CheckString(2)))
		l.Push(lua.LBool(err == nil))
		return 1
	}))
	nk.RawSetString("match_create", state.NewFunction(func(l *lua.LState) int {
		l.Push(lua.LString("test-room-id"))
		return 1
	}))
	nk.RawSetString("match_list", state.NewFunction(func(l *lua.LState) int {
		l.Push(l.NewTable())
		return 1
	}))
	state.PreloadModule("nakama", func(l *lua.LState) int {
		l.Push(nk)
		return 1
	})

	moduleDir, err := filepath.Abs(filepath.Join("..", "data", "modules"))
	if err != nil {
		t.Fatalf("resolve Lua module directory: %v", err)
	}
	packageTable := state.GetGlobal("package")
	state.SetField(packageTable, "path", lua.LString(filepath.Join(moduleDir, "?.lua")+";"+state.GetField(packageTable, "path").String()))

	if err := state.DoString(`require("schoolchaos_room_rpc")`); err != nil {
		t.Fatalf("load production room RPC module: %v", err)
	}
	if err := state.DoString(roomLuaTestHarness); err != nil {
		t.Fatalf("load in-memory room test harness: %v", err)
	}
	return runtime
}

func (runtime *schoolChaosLuaTestRuntime) callRPC(t *testing.T, rpcID, payload string) string {
	t.Helper()
	handler, ok := runtime.rpcs[rpcID]
	if !ok {
		t.Fatalf("RPC %q was not registered", rpcID)
	}

	runtime.state.Push(handler)
	context := runtime.state.NewTable()
	runtime.state.SetField(context, "user_id", lua.LString(roomTestUserID))
	runtime.state.Push(context)
	runtime.state.Push(lua.LString(payload))
	if err := runtime.state.PCall(2, 1, nil); err != nil {
		t.Fatalf("RPC %q failed: %v", rpcID, err)
	}
	response := runtime.state.Get(-1)
	runtime.state.Pop(1)
	value, ok := response.(lua.LString)
	if !ok {
		t.Fatalf("RPC %q returned %s, want a JSON string", rpcID, response.Type())
	}
	return string(value)
}

func jsonValueToLua(state *lua.LState, value interface{}) lua.LValue {
	switch value := value.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(value)
	case float64:
		return lua.LNumber(value)
	case string:
		return lua.LString(value)
	case []interface{}:
		result := state.NewTable()
		for _, item := range value {
			result.Append(jsonValueToLua(state, item))
		}
		return result
	case map[string]interface{}:
		result := state.NewTable()
		for key, item := range value {
			result.RawSetString(key, jsonValueToLua(state, item))
		}
		return result
	default:
		return lua.LString(fmt.Sprint(value))
	}
}

func luaValueToJSON(value lua.LValue) interface{} {
	if value == lua.LNil {
		return nil
	}
	switch value := value.(type) {
	case lua.LBool:
		return bool(value)
	case lua.LNumber:
		return float64(value)
	case lua.LString:
		return string(value)
	case *lua.LTable:
		length := value.Len()
		array, count := length > 0, 0
		value.ForEach(func(key, _ lua.LValue) {
			count++
			number, ok := key.(lua.LNumber)
			if !ok || float64(number) != float64(int(number)) || int(number) < 1 || int(number) > length {
				array = false
			}
		})
		if array && count == length {
			result := make([]interface{}, length)
			for index := 1; index <= length; index++ {
				result[index-1] = luaValueToJSON(value.RawGetInt(index))
			}
			return result
		}
		result := make(map[string]interface{})
		value.ForEach(func(key, item lua.LValue) {
			if name, ok := key.(lua.LString); ok {
				result[string(name)] = luaValueToJSON(item)
			}
		})
		return result
	default:
		return nil
	}
}
