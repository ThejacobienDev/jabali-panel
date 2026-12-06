package commands

import (
	"bytes"
	"io"
	"testing"
)

func TestWordPressInventoryBounds(t *testing.T) {
	valid := []byte(`{"name":"hello","status":"inactive","version":"1.0"}`)
	lists := []struct {
		input []byte
		ok    bool
	}{
		{[]byte("[]"), true},
		{append(append([]byte("["), valid...), ']'), true},
		{[]byte("null"), false},
		{[]byte(`[{"name":"example","status":"unrecognized","version":""}]`), false},
		{[]byte(`[{"name":"bad\u0000name","status":"inactive","version":""}]`), false},
		{append(append([]byte("["), bytes.Repeat(append(bytes.Clone(valid), ','), wordpressInventoryMaxItems)...), append(valid, ']')...), false},
	}
	for _, x := range lists {
		if _, err := decodeWordPressInventory(x.input, map[string]bool{"inactive": true}); (err == nil) != x.ok {
			t.Fatalf("len %d: expected success %v, error %v", len(x.input), x.ok, err)
		}
	}
	output := &wordpressInventoryOutput{}
	if _, err := output.Write(make([]byte, wordpressInventoryMaxOutput)); err != nil {
		t.Fatal(err)
	}
	if _, err := output.Write([]byte("a")); err == nil || output.buffer.Len() != wordpressInventoryMaxOutput {
		t.Fatal("stdout capture exceeded its cap")
	}
	overflow := &wordpressInventoryOutput{}
	source := struct{ io.Reader }{Reader: bytes.NewReader(make([]byte, wordpressInventoryMaxOutput+1))}
	if _, err := io.Copy(overflow, source); err == nil || overflow.buffer.Len() > wordpressInventoryMaxOutput {
		t.Fatal("stream copy bypassed the capture cap")
	}
	p := wordpressInventoryParams{UserID: "user1", OSUser: "alice", Domain: "example.com",
		DocRoot: "/home/alice/domains/example.com/public_html", Subdirectory: "../private"}
	if _, err := p.installRoot(); err == nil {
		t.Fatal("a path traversal was accepted")
	}
}
