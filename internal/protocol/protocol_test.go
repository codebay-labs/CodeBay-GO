package protocol

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestDecodeRequest(t *testing.T) {
	req, err := DecodeRequest([]byte(`{"id":"7","method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "ping" || string(req.ID) != `"7"` {
		t.Fatalf("decoded %+v", req)
	}
}

func TestDecodeRequestRejectsMalformed(t *testing.T) {
	cases := []string{
		`{`,
		`{"id":"1"}`,
		`{"method":"ping"}`,
		`{"id":null,"method":"ping"}`,
	}
	for _, body := range cases {
		_, err := DecodeRequest([]byte(body))
		if err == nil {
			t.Fatalf("accepted %s", body)
		}
		var coded *Error
		if !errors.As(err, &coded) || coded.Code != CodeInvalidRequest {
			t.Fatalf("wrong error for %s: %v", body, err)
		}
	}
}

func TestEncodeResponseResult(t *testing.T) {
	b := EncodeResponse(json.RawMessage(`"9"`), map[string]any{"pong": true}, nil)
	var resp struct {
		ID     json.RawMessage
		Result struct {
			Pong bool
		}
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		t.Fatal(err)
	}
	if string(resp.ID) != `"9"` || !resp.Result.Pong {
		t.Fatalf("response %s", b)
	}
}

func TestEncodeResponseErrorKeepsCode(t *testing.T) {
	b := EncodeResponse(json.RawMessage(`"1"`), nil, Errorf(CodeBusy, "try later"))
	var resp Response
	if err := json.Unmarshal(b, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != CodeBusy || resp.Result != nil {
		t.Fatalf("response %+v", resp)
	}
}

func TestEncodeResponseWrapsPlainErrorAsInternal(t *testing.T) {
	b := EncodeResponse(json.RawMessage(`"1"`), nil, errors.New("boom"))
	var resp Response
	_ = json.Unmarshal(b, &resp)
	if resp.Error == nil || resp.Error.Code != CodeInternal {
		t.Fatalf("response %+v", resp)
	}
}

func TestEncodeEventCarriesSeq(t *testing.T) {
	b, err := EncodeEvent(42, "attention.raised", map[string]any{"id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	var ev Event
	if err := json.Unmarshal(b, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Seq != 42 || ev.Type != "attention.raised" || len(ev.Payload) == 0 {
		t.Fatalf("event %+v", ev)
	}
}
