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
