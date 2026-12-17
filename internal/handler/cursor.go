package handler

import (
	"encoding/base64"
	"fmt"

	"github.com/gremislaw/veridex/internal/repo"
)

// Курсор непрозрачный для клиента: "блок:индекс" в base64
func encodeCursor(c repo.LogCursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:%d", c.BlockNumber, c.LogIndex)))
}

func decodeCursor(s string) (repo.LogCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return repo.LogCursor{}, err
	}
	var c repo.LogCursor
	if _, err := fmt.Sscanf(string(raw), "%d:%d", &c.BlockNumber, &c.LogIndex); err != nil {
		return repo.LogCursor{}, err
	}
	return c, nil
}
