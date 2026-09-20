package op

import (
	"context"
	"path/filepath"
	"testing"

	dbpkg "github.com/U188/octopus/internal/db"
	"github.com/U188/octopus/internal/model"
)

// setupChannelKeySaveDB 初始化一个临时 SQLite 库并写入一个渠道 + key，
// 用于验证 write-behind 缓存的落库任务。
func setupChannelKeySaveDB(t *testing.T, channelID, keyID int) context.Context {
	t.Helper()

	if dbpkg.GetDB() != nil {
		_ = dbpkg.Close()
	}
	dbPath := filepath.Join(t.TempDir(), "octopus-channel-key-save.db")
	if err := dbpkg.InitDB("sqlite", dbPath, false); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = dbpkg.Close() })

	ctx := context.Background()
	// 先建 channel 满足 channel_keys 的外键约束。
	dbChannel := model.Channel{ID: channelID, Name: "save-test", Enabled: true}
	if err := dbpkg.GetDB().WithContext(ctx).Create(&dbChannel).Error; err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	key := model.ChannelKey{ID: keyID, ChannelID: channelID, ChannelKey: "sk-save-test", Enabled: true}
	if err := dbpkg.GetDB().WithContext(ctx).Create(&key).Error; err != nil {
		t.Fatalf("seed channel key: %v", err)
	}

	ch := model.Channel{ID: channelID, Name: "save-test", Enabled: true, Keys: []model.ChannelKey{key}}
	channelCache.Set(channelID, ch)
	channelKeyCache.Set(keyID, key)
	t.Cleanup(func() {
		channelCache.Del(channelID)
		channelKeyCache.Del(keyID)
		channelKeyCacheNeedUpdateLock.Lock()
		delete(channelKeyCacheNeedUpdate, keyID)
		channelKeyCacheNeedUpdateLock.Unlock()
	})
	return ctx
}

// TestChannelKeySaveDBPersistsDirtyUsage 验证周期落库把内存中累加的用量写回数据库，
// 并在成功后清空脏集，避免重复落库。这是 ChannelKey write-behind 崩溃丢数据修复的核心保证。
func TestChannelKeySaveDBPersistsDirtyUsage(t *testing.T) {
	const (
		channelID = 920001
		keyID     = 920002
	)
	ctx := setupChannelKeySaveDB(t, channelID, keyID)

	// 运行时累加：仅写内存并标脏。
	if err := ChannelKeyAddUsage(channelID, keyID, 1.25, 200, 1700000123); err != nil {
		t.Fatalf("ChannelKeyAddUsage: %v", err)
	}
	if err := ChannelKeyAddUsage(channelID, keyID, 0.75, 429, 1700000456); err != nil {
		t.Fatalf("ChannelKeyAddUsage: %v", err)
	}

	channelKeyCacheNeedUpdateLock.Lock()
	dirtyBefore := len(channelKeyCacheNeedUpdate)
	channelKeyCacheNeedUpdateLock.Unlock()
	if dirtyBefore != 1 {
		t.Fatalf("expected 1 dirty key before save, got %d", dirtyBefore)
	}

	// 落库前数据库仍是初始值，用量只在内存。
	var beforeRow model.ChannelKey
	if err := dbpkg.GetDB().WithContext(ctx).First(&beforeRow, keyID).Error; err != nil {
		t.Fatalf("load before save: %v", err)
	}
	if beforeRow.TotalCost != 0 {
		t.Fatalf("expected DB total cost 0 before flush, got %v", beforeRow.TotalCost)
	}

	// 执行周期落库。
	if err := ChannelKeySaveDB(ctx); err != nil {
		t.Fatalf("ChannelKeySaveDB: %v", err)
	}

	var afterRow model.ChannelKey
	if err := dbpkg.GetDB().WithContext(ctx).First(&afterRow, keyID).Error; err != nil {
		t.Fatalf("load after save: %v", err)
	}
	if afterRow.TotalCost != 2.0 {
		t.Fatalf("expected DB total cost 2.0 after flush, got %v", afterRow.TotalCost)
	}
	if afterRow.StatusCode != 429 {
		t.Fatalf("expected DB status code 429 after flush, got %d", afterRow.StatusCode)
	}
	if afterRow.LastUseTimeStamp != 1700000456 {
		t.Fatalf("expected DB last use 1700000456 after flush, got %d", afterRow.LastUseTimeStamp)
	}

	// 成功落库后脏集应被清空，避免下一轮无谓重写。
	channelKeyCacheNeedUpdateLock.Lock()
	dirtyAfter := len(channelKeyCacheNeedUpdate)
	channelKeyCacheNeedUpdateLock.Unlock()
	if dirtyAfter != 0 {
		t.Fatalf("expected dirty set cleared after successful save, got %d", dirtyAfter)
	}

	// 无脏数据时再次落库应是 no-op 且不报错。
	if err := ChannelKeySaveDB(ctx); err != nil {
		t.Fatalf("ChannelKeySaveDB no-op: %v", err)
	}
}
