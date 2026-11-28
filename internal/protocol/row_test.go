package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestRowCount(t *testing.T) {
	tests := []struct {
		tag  string
		want int64
		err  bool
	}{
		{"SELECT 3", 3, false},
		{"SELECT 0", 0, false},
		{"INSERT 0 1", 1, false},
		{"UPDATE 4", 4, false},
		{"SELECT", 0, true},
		{"SELECT x", 0, true},
	}
	for _, tt := range tests {
		got, err := RowCount(tt.tag)
		if tt.err {
			if err == nil {
				t.Errorf("%q: expected error", tt.tag)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tt.tag, err)
		} else if got != tt.want {
			t.Errorf("%q: got %d want %d", tt.tag, got, tt.want)
		}
	}
}

func TestParseFieldsIgnoresTableOID(t *testing.T) {
	a := rowDesc("id", 20, 1001)
	b := rowDesc("id", 20, 2002)

	fa, err := ParseFields(a)
	if err != nil {
		t.Fatal(err)
	}
	fb, err := ParseFields(b)
	if err != nil {
		t.Fatal(err)
	}
	if !SameSchema(fa, fb) {
		t.Fatalf("same name and type should match across shards: %#v %#v", fa, fb)
	}

	c := rowDesc("name", 20, 1001)
	fc, err := ParseFields(c)
	if err != nil {
		t.Fatal(err)
	}
	if SameSchema(fa, fc) {
		t.Fatal("different column names should not match")
	}
}

func TestCommandCompleteRoundTrip(t *testing.T) {
	msg := CommandComplete("SELECT 3")
	if msg.Type != MsgCommandComplete {
		t.Fatalf("type %q", msg.Type)
	}
	if CommandTag(msg) != "SELECT 3" {
		t.Fatalf("tag %q", CommandTag(msg))
	}
}

func TestParseDataRow(t *testing.T) {
	truncated := dataRow([]byte("hello"))
	truncated.Payload = truncated.Payload[:len(truncated.Payload)-2]

	tests := []struct {
		name string
		msg  *Message
		want [][]byte
		err  bool
	}{
		{"null", dataRow(nil), [][]byte{nil}, false},
		{"empty string", dataRow([]byte{}), [][]byte{{}}, false},
		{"two columns", dataRow([]byte("10"), []byte("a")), [][]byte{[]byte("10"), []byte("a")}, false},
		{"truncated value", truncated, nil, true},
		{"wrong type", &Message{Type: MsgRowDescription}, nil, true},
	}

	for _, tt := range tests {
		got, err := ParseDataRow(tt.msg)
		if tt.err {
			if err == nil {
				t.Errorf("%s: expected error", tt.name)
			}
			continue
		}

		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}

		if len(got) != len(tt.want) {
			t.Errorf("%s: got %d columns want %d", tt.name, len(got), len(tt.want))
			continue
		}

		for i := range tt.want {
			// bytes.Equal treats nil and empty as equal. NULL and '' are not.
			if (got[i] == nil) != (tt.want[i] == nil) || !bytes.Equal(got[i], tt.want[i]) {
				t.Errorf("%s: column %d: got %q want %q", tt.name, i, got[i], tt.want[i])
			}
		}
	}
}

func rowDesc(name string, typeOID, tableOID uint32) *Message {
	var buf bytes.Buffer
	binary.Write(&buf, binary.BigEndian, int16(1))
	buf.WriteString(name)
	buf.WriteByte(0)
	binary.Write(&buf, binary.BigEndian, tableOID)
	binary.Write(&buf, binary.BigEndian, int16(1))
	binary.Write(&buf, binary.BigEndian, typeOID)
	binary.Write(&buf, binary.BigEndian, int16(8))
	binary.Write(&buf, binary.BigEndian, int32(-1))
	binary.Write(&buf, binary.BigEndian, int16(0))
	return &Message{Type: MsgRowDescription, Payload: buf.Bytes()}
}

// dataRow builds a 'D' message. A nil column is written as NULL (length -1).
func dataRow(cols ...[]byte) *Message {
	var buf bytes.Buffer
	binary.Write(&buf, binary.BigEndian, int16(len(cols)))
	for _, col := range cols {
		if col == nil {
			binary.Write(&buf, binary.BigEndian, int32(-1))
			continue
		}

		binary.Write(&buf, binary.BigEndian, int32(len(col)))
		buf.Write(col)
	}

	return &Message{Type: MsgDataRow, Payload: buf.Bytes()}
}
