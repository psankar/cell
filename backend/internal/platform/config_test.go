package platform

import "testing"

func TestLoadRequiresCellAndDatabase(t *testing.T) {
	t.Setenv("CELL_ID", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("MESH_SHARED_SECRET", "test-secret-12345")
	if _, err := Load("test", "8080"); err == nil {
		t.Fatal("expected missing CELL_ID error")
	}

	t.Setenv("CELL_ID", "ind1")
	if _, err := Load("test", "8080"); err == nil {
		t.Fatal("expected missing DATABASE_URL error")
	}
}

func TestLoadParsesRoutes(t *testing.T) {
	t.Setenv("CELL_ID", "ind1")
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("MESH_SHARED_SECRET", "test-secret-12345")
	t.Setenv("CELL_ROUTES", " deu1=http://10.80.0.2:8082/,usa1=http://10.80.0.3:8082 ")
	config, err := Load("test", "8080")
	if err != nil {
		t.Fatal(err)
	}
	if len(config.CellRoutes) != 2 || config.CellRoutes["deu1"] != "http://10.80.0.2:8082" {
		t.Fatalf("unexpected routes: %#v", config.CellRoutes)
	}
}
