package lan

// store_test.go — SQLite 聊天记录存储测试
// 验证：建库/插入/历史读取/图片 BLOB 往返。

import (
	"bytes"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore 失败: %v", err)
	}
	defer s.Close()

	// 文本记录
	id1 := s.Append(ChatRecord{PeerKey: "1.2.3.4:100", Peer: "Bob", Dir: "out", Kind: "text", Text: "你好"})
	if id1 <= 0 {
		t.Fatal("Append 返回无效 ID")
	}
	// 文件记录
	s.Append(ChatRecord{PeerKey: "1.2.3.4:100", Peer: "Bob", Dir: "in", Kind: "file", Name: "a.zip", Size: 123, Status: "done"})
	// 图片记录（BLOB）
	img := []byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4, 5}
	id3 := s.Append(ChatRecord{PeerKey: "1.2.3.4:100", Peer: "Bob", Dir: "in", Kind: "image", Name: "p.png", Size: uint64(len(img)), Img: img, ImgMime: "image/png"})

	// 历史：按 peer 过滤、正序、不含 BLOB
	recs, err := s.History("1.2.3.4:100", 10)
	if err != nil || len(recs) != 3 {
		t.Fatalf("History 不符: n=%d err=%v", len(recs), err)
	}
	if recs[0].Text != "你好" || recs[0].ID != id1 {
		t.Fatalf("首条记录不符: %+v", recs[0])
	}
	if recs[1].Kind != "file" || recs[1].Status != "done" {
		t.Fatalf("第二条记录不符: %+v", recs[1])
	}
	if recs[2].ID != id3 || len(recs[2].Img) != 0 { // 历史不带 BLOB
		t.Fatalf("第三条记录不符: %+v", recs[2])
	}

	// 其他 peer 过滤
	other, err := s.History("9.9.9.9:1", 10)
	if err != nil || len(other) != 0 {
		t.Fatalf("空 peer 历史应为空: n=%d err=%v", len(other), err)
	}

	// 图片 BLOB 往返
	got, mime, err := s.Image(id3)
	if err != nil || !bytes.Equal(got, img) || mime != "image/png" {
		t.Fatalf("Image 往返不符: mime=%q err=%v", mime, err)
	}

	// limit 截尾（取最新 2 条）
	limited, err := s.History("1.2.3.4:100", 2)
	if err != nil || len(limited) != 2 || limited[0].ID != id3-1 {
		t.Fatalf("limit 截尾不符: n=%d", len(limited))
	}
}
