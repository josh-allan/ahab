package ahab

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRememberAddsAndReplaces(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a", "compose.yaml")
	b := filepath.Join(dir, "b", "compose.yaml")
	writeFile(t, a, "services: {}\n")
	writeFile(t, b, "services: {}\n")
	writeFile(t, filepath.Join(dir, catalogueFile), "rootless b/compose.yaml\n")

	if err := remember(dir, []Stack{{Context: "rootless", File: a}, {Context: "default", File: b}}); err != nil {
		t.Fatal(err)
	}
	got, err := readCatalogue(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Stack{{Context: "default", File: b}, {Context: "rootless", File: a}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("catalogue = %+v, want %+v", got, want)
	}
}

func TestRememberCreatesTheCatalogue(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a", "compose.yaml")
	writeFile(t, a, "services: {}\n")

	if err := remember(dir, []Stack{{Context: "rootless", File: a}}); err != nil {
		t.Fatal(err)
	}
	got, err := readCatalogue(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Stack{{Context: "rootless", File: a}}; !reflect.DeepEqual(got, want) {
		t.Errorf("catalogue = %+v, want %+v", got, want)
	}
}

func TestForgetRemovesOnlyTheGivenFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a", "compose.yaml")
	b := filepath.Join(dir, "b", "compose.yaml")
	writeFile(t, a, "services: {}\n")
	writeFile(t, b, "services: {}\n")
	writeFile(t, filepath.Join(dir, catalogueFile), "rootless a/compose.yaml\nrootless b/compose.yaml\n")

	if err := forget(dir, []Stack{{File: a}}); err != nil {
		t.Fatal(err)
	}
	got, err := readCatalogue(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Stack{{Context: "rootless", File: b}}; !reflect.DeepEqual(got, want) {
		t.Errorf("catalogue = %+v, want %+v", got, want)
	}
}

func TestForgetWithoutCatalogue(t *testing.T) {
	if err := forget(t.TempDir(), []Stack{{File: "/x/compose.yaml"}}); !errors.Is(err, ErrNoCatalogue) {
		t.Errorf("forget = %v, want ErrNoCatalogue", err)
	}
}

func TestDrift(t *testing.T) {
	kept := Stack{Context: "rootless", File: "/d/kept/compose.yaml"}
	idle := Stack{Context: "rootless", File: "/d/idle/compose.yaml"}
	stray := Stack{Context: "rootless", File: "/d/app/compose.yaml"}
	otherContext := Stack{Context: "default", File: "/d/kept/compose.yaml"}

	untracked, stopped := drift([]Stack{kept, idle}, []Stack{kept, stray, otherContext})
	if want := []Stack{stray, otherContext}; !reflect.DeepEqual(untracked, want) {
		t.Errorf("untracked = %+v, want %+v", untracked, want)
	}
	if want := []Stack{idle}; !reflect.DeepEqual(stopped, want) {
		t.Errorf("stopped = %+v, want %+v", stopped, want)
	}
}
