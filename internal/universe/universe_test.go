package universe

import "testing"

func TestParseText(t *testing.T) {
	in := []byte("# comment\n\n  aapl  # note\nmsft\nAAPL\n\nbrk.b\nnot a symbol\n")
	got, err := Parse("tickers.txt", in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"AAPL", "MSFT", "BRK.B"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}

func TestParseJSON(t *testing.T) {
	in := []byte(`{"symbols":["msft",{"symbol":"aapl"},"MSFT"]}`)
	got, err := Parse("tickers.json", in)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "MSFT" || got[1] != "AAPL" {
		t.Fatalf("got %v", got)
	}
}

func TestParseJSONMissing(t *testing.T) {
	if _, err := Parse("tickers.json", []byte(`{}`)); err == nil {
		t.Fatal("expected error")
	}
}
