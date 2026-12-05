package migrations

import (
	"strconv"
	"strings"
	"testing"
)

func TestEmbeddedMigrationsMatchExpectedVersion(t *testing.T) {
	entries, err := FS.ReadDir(".")
	if err != nil {
		t.Fatalf("读取嵌入迁移失败: %v", err)
	}
	var max uint
	up, down := 0, 0
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".up.sql") {
			up++
		} else if strings.HasSuffix(name, ".down.sql") {
			down++
		} else {
			continue
		}
		idx := strings.IndexByte(name, '_')
		if idx <= 0 {
			t.Fatalf("迁移文件名缺少版本号: %s", name)
		}
		v, err := strconv.ParseUint(name[:idx], 10, 32)
		if err != nil {
			t.Fatalf("迁移文件名版本号非法 %s: %v", name, err)
		}
		if uint(v) > max {
			max = uint(v)
		}
	}
	if up == 0 || up != down {
		t.Fatalf("up/down 迁移数量不一致或为空: up=%d down=%d", up, down)
	}
	if max != ExpectedVersion {
		t.Fatalf("最大迁移版本 %d 与 ExpectedVersion %d 不一致，请同步更新", max, ExpectedVersion)
	}
}
