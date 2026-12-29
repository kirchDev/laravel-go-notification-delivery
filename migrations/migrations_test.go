package migrations

import "testing"

func TestTheUniquePreferenceFitsAMySQLIndex(t *testing.T) {
	for keyType, keyBytes := range map[KeyType]int{ID: 8, UUID: 36 * 4, ULID: 26 * 4} {
		// notifiable_type and type have 255 characters each.
		if size := (255+255+channelLength(keyType))*4 + keyBytes; size > 3072 {
			t.Errorf("%s: the index takes %d bytes, and MySQL allows 3072", keyType, size)
		}
	}
	if channelLength(ID) != 255 {
		t.Error("the default schema differs from laravel-notification-delivery's")
	}
}
