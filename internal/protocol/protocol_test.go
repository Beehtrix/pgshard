package protocol

import (
	"bytes"
	"errors"
	"testing"
)

func TestReadMessage(t *testing.T) {
	in := bytes.NewReader([]byte{'Q', 0, 0, 0, 11, 'S', 'E', 'L', 'E', 'C', 'T', 0})
	msg, err := ReadMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != 'Q' || msg.QueryString() != "SELECT" {
		t.Errorf("got %q %q", msg.Type, msg.QueryString())
	}
}

func TestReadMessageRejectsBadLength(t *testing.T) {
	in := bytes.NewReader([]byte{'Q', 0, 0, 0, 2})
	if _, err := ReadMessage(in); !errors.Is(err, ErrMessageTooLarge) {
		t.Errorf("expected ErrMessageTooLarge, got %v", err)
	}
}

func TestIsAuthOk(t *testing.T) {
	if !IsAuthOk(AuthenticationOk()) {
		t.Error("AuthenticationOk not recognised")
	}
	sasl := &Message{Type: MsgAuthentication, Payload: []byte{0, 0, 0, 10}}
	if IsAuthOk(sasl) {
		t.Error("SASL request treated as ok")
	}
	if IsAuthOk(&Message{Type: MsgAuthentication}) {
		t.Error("empty payload treated as ok")
	}
}

func TestErrorCode(t *testing.T) {
	tests := []struct {
		name string
		msg  *Message
		want string
	}{
		{"error response", ErrorResponse("42P01", "relation does not exist"), "42P01"},
		{"no code field", &Message{Type: MsgErrorResponse, Payload: []byte("SERROR\x00Mboom\x00\x00")}, ""},
		{"truncated code", &Message{Type: MsgErrorResponse, Payload: []byte("SERROR\x00C42P")}, ""},
		{"empty payload", &Message{Type: MsgErrorResponse}, ""},
		// A notice has the same field layout and its own C field. It is not an error.
		{"notice response", &Message{Type: MsgNoticeResponse, Payload: []byte("SNOTICE\x00C00000\x00\x00")}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ErrorCode(tt.msg); got != tt.want {
				t.Errorf("ErrorCode = %q, want %q", got, tt.want)
			}
		})
	}
}
