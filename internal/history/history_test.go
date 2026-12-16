package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordQueryAndPlayers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-time.Hour)
	s.Record(Event{Outcome: OutcomePlayed, Player: "Steve", IP: "192.0.2.1", Host: "a.example.com", Route: "modpack", Started: t0, Seconds: 600})
	s.Record(Event{Outcome: OutcomeOffline, Player: "Alex", IP: "192.0.2.2", Host: "b.example.com", Route: "lab", Started: t0.Add(time.Minute)})
	s.Record(Event{Outcome: OutcomeBanned, Player: "steve", IP: "198.51.100.9", Host: "a.example.com", Route: "modpack", Started: t0.Add(2 * time.Minute), Reason: "spam"})
	s.Record(Event{Outcome: OutcomeUnknown, Player: "?", IP: "203.0.113.5", Host: "errado.example.com", Started: t0.Add(3 * time.Minute)})

	all, next := s.Query(Filter{})
	if len(all) != 4 || next != 0 || all[0].Outcome != OutcomeUnknown {
		t.Fatalf("Query: %d eventos, next %d, primeiro %+v", len(all), next, all[0])
	}
	page, next := s.Query(Filter{Limit: 2})
	if len(page) != 2 || next == 0 {
		t.Fatalf("página 1: %d %d", len(page), next)
	}
	page2, next2 := s.Query(Filter{Limit: 2, Before: next})
	if len(page2) != 2 || next2 != 0 || page2[1].Player != "Steve" {
		t.Fatalf("página 2: %+v %d", page2, next2)
	}
	if got, _ := s.Query(Filter{Query: "STEVE"}); len(got) != 2 {
		t.Fatalf("busca por nick: %d", len(got))
	}
	if got, _ := s.Query(Filter{Query: "198.51"}); len(got) != 1 {
		t.Fatalf("busca por IP: %d", len(got))
	}
	if got, _ := s.Query(Filter{Outcome: OutcomeBanned, Route: "modpack"}); len(got) != 1 {
		t.Fatalf("filtro: %d", len(got))
	}

	players := s.Players("")
	if len(players) != 2 {
		t.Fatalf("jogadores: %+v", players)
	}
	var steve Player
	for _, p := range players {
		if p.Player == "steve" {
			steve = p
		}
	}
	if steve.Sessions != 1 || steve.Blocked != 1 || steve.Seconds != 600 || steve.IPs != 2 || steve.LastIP != "198.51.100.9" {
		t.Fatalf("resumo do Steve: %+v", steve)
	}
	s.Close()

	// Recarrega do arquivo, com uma linha quebrada no fim.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"id":99,"outco`)
	f.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got, _ := s2.Query(Filter{}); len(got) != 4 {
		t.Fatalf("recarregado: %d eventos", len(got))
	}
	s2.Record(Event{Outcome: OutcomePlayed, Player: "Novo", Started: time.Now()})
	if got, _ := s2.Query(Filter{Limit: 1}); got[0].ID != 5 {
		t.Fatalf("ID depois de recarregar: %d", got[0].ID)
	}
}

func TestRetention(t *testing.T) {
	s := NewMemory()
	s.Record(Event{Outcome: OutcomePlayed, Player: "Velho", Started: time.Now().Add(-Retention - 48*time.Hour)})
	s.Record(Event{Outcome: OutcomePlayed, Player: "Recente", Started: time.Now()})
	got, _ := s.Query(Filter{})
	if len(got) != 1 || got[0].Player != "Recente" {
		t.Fatalf("retenção: %+v", got)
	}
}
