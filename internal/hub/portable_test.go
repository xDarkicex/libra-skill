package hub

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortableMode(t *testing.T) {
	for _, tt := range []struct {
		current, prior File
		want           os.FileMode
	}{
		{File{0666, "new"}, File{0751, "old"}, 0751},
		{File{0444, "new"}, File{0751, "old"}, 0551},
		{File{0666, "new"}, File{}, 0600},
		{File{0777, ""}, File{0600, "old"}, 0700},
	} {
		if got := portableMode(tt.current, tt.prior); got != tt.want {
			t.Errorf("got %o want %o", got, tt.want)
		}
	}
}
func TestPortableInventory(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(src, "nested", "tool")
	if err := os.WriteFile(p, []byte("test"), 0751); err != nil {
		t.Fatal(err)
	}
	files, err := scan(src, false)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := files["nested/tool"]
	if !ok {
		t.Fatal(files)
	}
	f.Mode = 0751
	files["nested/tool"] = f
	if err = files.copy(src, dst); err != nil {
		t.Fatal(err)
	}
	if err = verifyCopy(dst, files); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dst, "nested", "tool"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if verifyCopy(dst, files) == nil {
		t.Fatal("accepted changed bytes")
	}
}
func TestUnsafeInventoryPaths(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	f := File{Mode: 0700}
	for _, bad := range []string{"../escape", "a/../b", "/absolute", "."} {
		if (Inventory{bad: f}).copy(src, dst) == nil {
			t.Fatal(bad)
		}
	}
}
