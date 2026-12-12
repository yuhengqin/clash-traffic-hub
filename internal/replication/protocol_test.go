package replication

import (
	"context"
	"testing"
	"time"
)

func TestClockOffsetExcludesLongPoll(t *testing.T) {
	h := HubTime{ServerTimeMS: 161100, WaitMS: 120000}
	// 200 毫秒往返，Hub 时钟比 Agent 快 40 秒。
	if offset := h.Offset(1000, 121200, 0); offset != 40000 || MinuteShift(offset) != minuteMS {
		t.Fatalf("offset=%d shift=%d", offset, MinuteShift(offset))
	}
	if h.Offset(1000, 125000, 11000) != 11000 {
		t.Fatal("slow sample changed previous offset")
	}
	for ms, want := range map[int64]int64{-30000: -minuteMS, -29999: 0, 29999: 0, 30000: minuteMS} {
		if got := MinuteShift(ms); got != want {
			t.Fatalf("offset %d: got %d", ms, got)
		}
	}
}

func TestAcknowledgementIdentityAndHeartbeat(t *testing.T) {
	b := Batch{ProtocolVersion: ProtocolVersion, Epoch: "0123456789abcdef0123456789abcdef", HubID: "left", DeviceID: "device"}
	if b.Validate("device") == nil {
		t.Fatal("hub must not accept itself as an agent")
	}
	if err := b.Validate("center"); err != nil {
		t.Fatal(err)
	}
	a := Ack{Digest: b.Digest(), ProtocolVersion: ProtocolVersion, Epoch: b.Epoch, HubID: "right", OK: true}
	if a.Confirms(b) {
		t.Fatal("wrong Hub confirmed heartbeat")
	}
	a.HubID = b.HubID
	if !a.Confirms(b) {
		t.Fatal("heartbeat not acknowledged")
	}
	b.Buckets = []Bucket{{AgentBucketStart: minuteMS, RuleGroup: "match", BucketStart: minuteMS, BucketEnd: minuteMS * 2}}
	if a.Confirms(b) {
		t.Fatal("heartbeat confirmed a non-empty batch")
	}
	b.HeartbeatMS = (11 * time.Minute).Milliseconds()
	if b.Validate("center") == nil {
		t.Fatal("accepted excessive heartbeat")
	}
}

func TestWaitingForDashboardCanBeCanceled(t *testing.T) {
	var watch Watch
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := watch.Wait(ctx, time.Now(), MaxWait); err != context.Canceled {
		t.Fatalf("got %v", err)
	}
	if err := watch.Wait(context.Background(), time.Now(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestUploadEpochRequiresOriginalMinuteAndMatchingAck(t *testing.T) {
	b := Batch{ProtocolVersion: ProtocolVersion, HubID: "hub", DeviceID: "mac", Epoch: "ae669e01000000000000000000000000", Buckets: []Bucket{{RuleGroup: "match", BucketStart: minuteMS, BucketEnd: 2 * minuteMS}}}
	if b.Validate("hub") == nil {
		t.Fatal("missing agent minute")
	}
	b.Buckets[0].AgentBucketStart = minuteMS
	if err := b.Validate("hub"); err != nil {
		t.Fatal(err)
	}
	a := Ack{Digest: b.Digest(), ProtocolVersion: ProtocolVersion, OK: true, HubID: "hub", Accepted: 1}
	if a.Confirms(b) {
		t.Fatal("confirmed different epoch")
	}
	a.Epoch = b.Epoch
	if !a.Confirms(b) {
		t.Fatal("missing confirmation")
	}
	b.Epoch = "invalid"
	if b.Validate("hub") == nil {
		t.Fatal("accepted invalid epoch")
	}
}

func TestSameSizeAckCannotConfirmDifferentCountersOrDevice(t *testing.T) {
	b := Batch{ProtocolVersion: ProtocolVersion, Epoch: "0123456789abcdef0123456789abcdef", DeviceID: "mac", HubID: "hub", Buckets: []Bucket{{Upload: 1}}}
	a := Ack{ProtocolVersion: ProtocolVersion, Epoch: b.Epoch, HubID: b.HubID, OK: true, Digest: b.Digest(), Accepted: 1}
	if !a.Confirms(b) {
		t.Fatal("matching batch rejected")
	}
	b.Buckets[0].Upload++
	if a.Confirms(b) {
		t.Fatal("stale acknowledgement accepted")
	}
	b.Buckets[0].Upload--
	b.DeviceID = "other"
	if a.Confirms(b) {
		t.Fatal("other device accepted")
	}
}
