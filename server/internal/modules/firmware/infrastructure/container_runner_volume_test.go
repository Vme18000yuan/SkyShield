package infrastructure

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStorageMountsLimitWorkerToSampleAndRun(t *testing.T) {
	const run = "a28ce7db-d2f2-4a8a-bd5f-741ba08f80db"
	r := &ContainerRunner{Root: "/container-only/firmware", Volume: "tianqiong_firmware_data"}
	got, err := r.storageMounts("images/sample.bin", run)
	want := []string{"--mount", "type=volume,source=tianqiong_firmware_data,volume-subpath=images/sample.bin,target=/sample.bin,readonly", "--mount", "type=volume,source=tianqiong_firmware_data,volume-subpath=runs/" + run + ",target=/work"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts=%v err=%v", got, err)
	}
	for _, value := range got {
		if strings.Contains(value, r.Root) {
			t.Fatal("container path leaked into host mount")
		}
	}
}

func TestStorageMountsRejectPathAndOptionInjection(t *testing.T) {
	const run = "a28ce7db-d2f2-4a8a-bd5f-741ba08f80db"
	for _, key := range []string{"../other", "/etc/passwd", "images/a,target=/host", "images/a\\b", "images/a\x00b"} {
		if _, err := (&ContainerRunner{Volume: "firmware"}).storageMounts(key, run); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
	for _, volume := range []string{"../host", "bad,volume-subpath=/", "/host"} {
		if _, err := (&ContainerRunner{Volume: volume}).storageMounts("images/a", run); err == nil {
			t.Errorf("accepted volume %q", volume)
		}
	}
	if _, err := (&ContainerRunner{Volume: "firmware"}).storageMounts("images/a", "../run"); err == nil {
		t.Fatal("accepted invalid run")
	}
}

func TestStorageMountsPreserveNativeDeployment(t *testing.T) {
	const run = "a28ce7db-d2f2-4a8a-bd5f-741ba08f80db"
	got, err := (&ContainerRunner{Root: "/native/firmware"}).storageMounts("images/a", run)
	if err != nil || !strings.Contains(strings.Join(got, " "), "type=bind,source=/native/firmware/images/a,target=/sample.bin,readonly") {
		t.Fatalf("mounts=%v err=%v", got, err)
	}
}

func TestBaseArgsIncludesSELinuxLabelDisable(t *testing.T) {
	got := strings.Join((&ContainerRunner{}).baseArgs("fw-test"), " ")
	if !strings.Contains(got, "--security-opt label=disable") {
		t.Fatalf("baseArgs missing SELinux compatibility flag: %s", got)
	}
}

func TestGrypeDBMountsWhenPresent(t *testing.T) {
	root := t.TempDir()
	r := &ContainerRunner{Root: root, Volume: "tianqiong_firmware_data"}
	if got := r.grypeDBMounts(); len(got) != 0 {
		t.Fatalf("expected no mount before grype-db exists, got %v", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "grype-db"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := r.grypeDBMounts()
	want := []string{"--mount", "type=volume,source=tianqiong_firmware_data,volume-subpath=grype-db,target=/grype-db,readonly"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("volume grypeDBMounts=%v want=%v", got, want)
	}
	native := &ContainerRunner{Root: root}
	gotNative := native.grypeDBMounts()
	wantNative := []string{"--mount", "type=bind,source=" + filepath.Join(root, "grype-db") + ",target=/grype-db,readonly"}
	if !reflect.DeepEqual(gotNative, wantNative) {
		t.Fatalf("native grypeDBMounts=%v want=%v", gotNative, wantNative)
	}
}
