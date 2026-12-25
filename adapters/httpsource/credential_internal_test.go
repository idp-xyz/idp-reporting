package httpsource

import "testing"

// A refusal of an old token that arrives late does not take away the token that replaced it.
func TestALateRefusalKeepsTheNewerToken(t *testing.T) {
	s := &tokenSource{token: "newer"}
	if s.drop("older"); s.token != "newer" {
		t.Fatal("the newer token was dropped")
	}
	if s.drop("newer"); s.token != "" {
		t.Fatal("the refused token was kept")
	}
}
