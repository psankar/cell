package platform

import "testing"

func TestLoadRequiresCellAndDatabase(t *testing.T) {
	t.Setenv("CELL_ID", "")
	t.Setenv("DATABASE_URL", "")
	if _, err := Load("test", "8080"); err == nil {
		t.Fatal("expected missing CELL_ID error")
	}

	t.Setenv("CELL_ID", "ind1")
	if _, err := Load("test", "8080"); err == nil {
		t.Fatal("expected missing DATABASE_URL error")
	}
}

func TestLoadParsesPeers(t *testing.T) {
	t.Setenv("CELL_ID", "ind1")
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("INTERNAL_SERVER2_URLS", " http://10.80.0.2:8082/,http://10.80.0.3:8082 ")
	config, err := Load("test", "8080")
	if err != nil {
		t.Fatal(err)
	}
	if len(config.InternalPeers) != 2 || config.InternalPeers[0] != "http://10.80.0.2:8082" {
		t.Fatalf("unexpected peers: %#v", config.InternalPeers)
	}
}
