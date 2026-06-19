package model

import "testing"

func TestMessageV4WrapPreservesStableSenderID(t *testing.T) {
	msg := (&MessageV4{
		LocalID:        1,
		LocalType:      MessageTypeText,
		CreateTime:     1700000000,
		UserName:       "wxid_abc",
		MessageContent: []byte("张三:\nhello"),
		Status:         4,
	}).Wrap("12345@chatroom")

	if msg.SenderID != "wxid_abc" {
		t.Fatalf("SenderID = %q, want wxid_abc", msg.SenderID)
	}
	if msg.Sender != "张三" {
		t.Fatalf("Sender = %q, want 张三", msg.Sender)
	}
	if !msg.IsChatRoom {
		t.Fatalf("IsChatRoom = false, want true")
	}
}