package readcache

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
)

// shared is Redis's copies, used by every gateway of the country. A page
// that cannot be fetched or left there in time is simply made: Redis never
// holds a reader up, and after a few failures in a row it is left alone for
// a while.
type shared struct {
	redis    redis.UniversalClient
	failures atomic.Int32
	until    atomic.Int64
}

const (
	fetching  = 150 * time.Millisecond
	leaving   = time.Second
	failures  = 3
	leftAlone = 5 * time.Second
	// squeezed is the size from which a copy is compressed.
	squeezed = 4 << 10
)

var errAway = errors.New("readcache: Redis is left alone for now")

// label is what a shared copy says about itself, before its bytes.
type label struct {
	Key    string   `json:"key"`
	Era    string   `json:"era"`
	Count  int64    `json:"count"`
	Tables []string `json:"tables"`
	Made   int64    `json:"made"`
	Packed bool     `json:"packed,omitempty"`
}

func (s *shared) open() bool {
	return s.redis != nil && time.Now().UnixNano() > s.until.Load()
}

func (s *shared) note(err error) {
	if err == nil || errors.Is(err, redis.Nil) || errors.Is(err, context.Canceled) {
		s.failures.Store(0)
		return
	}
	if s.failures.Add(1) >= failures {
		s.failures.Store(0)
		s.until.Store(time.Now().Add(leftAlone).UnixNano())
	}
}

// get is the copy under key, nil when there is none. into is the kind of
// message it holds.
func (s *shared) get(ctx context.Context, key string, into proto.Message) (*kept, error) {
	if !s.open() {
		return nil, errAway
	}
	ctx, cancel := context.WithTimeout(ctx, fetching)
	defer cancel()
	raw, err := s.redis.Get(ctx, key).Bytes()
	s.note(err)
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	said, body, err := unwrap(raw)
	if err != nil {
		return nil, err
	}
	if said.Key != key {
		return nil, errors.New("readcache: a copy was found under another's name")
	}
	if err := proto.Unmarshal(body, into); err != nil {
		return nil, err
	}
	copied := &kept{era: said.Era, count: said.Count, tables: said.Tables, made: time.Unix(0, said.Made), value: into}
	copied.seen.Store(said.Made)
	return copied, nil
}

// put leaves copied under key.
func (s *shared) put(ctx context.Context, key string, copied *kept, keep time.Duration) error {
	message, ok := copied.value.(proto.Message)
	if !ok || !s.open() {
		return errAway
	}
	body, err := proto.Marshal(message)
	if err != nil {
		return err
	}
	raw, err := wrap(label{Key: key, Era: copied.era, Count: copied.count, Tables: copied.tables, Made: copied.made.UnixNano()}, body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, leaving)
	defer cancel()
	err = s.redis.Set(ctx, key, raw, keep).Err()
	s.note(err)
	return err
}

// claim says whether this process is the one to make key; the others look
// for its copy until patience ends.
func (s *shared) claim(ctx context.Context, key string) (mine bool, release func()) {
	none := func() {}
	if !s.open() {
		return true, none
	}
	at, cancel := context.WithTimeout(ctx, fetching)
	defer cancel()
	err := s.redis.SetArgs(at, key+":making", "1", redis.SetArgs{Mode: "NX", TTL: makingTime}).Err()
	s.note(err)
	if errors.Is(err, redis.Nil) {
		return false, none
	}
	if err != nil {
		return true, none
	}
	return true, func() {
		at, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetching)
		defer cancel()
		_ = s.redis.Del(at, key+":making").Err()
	}
}

const (
	makingTime = 15 * time.Second
	patience   = 3 * time.Second
	look       = 40 * time.Millisecond
)

func wrap(said label, body []byte) ([]byte, error) {
	var out bytes.Buffer
	if len(body) >= squeezed {
		said.Packed = true
	}
	head, err := json.Marshal(said)
	if err != nil {
		return nil, err
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(head))) //nolint:gosec // a label is small
	out.Write(size[:])
	out.Write(head)
	if !said.Packed {
		out.Write(body)
		return out.Bytes(), nil
	}
	pack, err := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := pack.Write(body); err != nil {
		return nil, err
	}
	// What is left inside comes out with Close: only then is it whole.
	if err := pack.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func unwrap(raw []byte) (label, []byte, error) {
	var said label
	if len(raw) < 4 {
		return said, nil, errors.New("readcache: a copy is cut short")
	}
	size := int(binary.BigEndian.Uint32(raw))
	if size > len(raw)-4 {
		return said, nil, errors.New("readcache: a copy is cut short")
	}
	if err := json.Unmarshal(raw[4:4+size], &said); err != nil {
		return said, nil, err
	}
	body := raw[4+size:]
	if !said.Packed {
		return said, body, nil
	}
	unpack, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return said, nil, err
	}
	body, err = io.ReadAll(io.LimitReader(unpack, 64<<20))
	return said, body, err
}
