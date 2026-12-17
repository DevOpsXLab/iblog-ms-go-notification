// Package links signs one-click unsubscribe links with HMAC-SHA256.
package links

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"

	"github.com/iBlog/iblog-ms-go-notification/internal/domain/notification"
)

type HMAC struct{ Key []byte }

func (h HMAC) Sign(userID int64, kind notification.Kind) string {
	m := hmac.New(sha256.New, h.Key)
	m.Write([]byte(strconv.FormatInt(userID, 10) + ":" + string(kind)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

func (h HMAC) Valid(userID int64, kind notification.Kind, sig string) bool {
	return hmac.Equal([]byte(h.Sign(userID, kind)), []byte(sig))
}
