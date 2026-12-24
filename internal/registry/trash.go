package registry

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Trash struct {
	Retention string        `json:"retention,omitempty"`
	Duration  time.Duration `json:"-"`
}

func (t *Trash) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*t = Trash{Duration: 30 * 24 * time.Hour}
	for key, raw := range fields {
		if key != "retention" {
			return fmt.Errorf("unknown trash field %q", key)
		}
		if err := json.Unmarshal(raw, &t.Retention); err != nil {
			return err
		}
		duration, err := trashDuration(t.Retention)
		if err != nil || duration <= 0 {
			return fmt.Errorf("invalid trash retention %q: expected a positive duration", t.Retention)
		}
		t.Duration = duration
	}
	return nil
}

func trashDuration(value string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.ParseInt(days, 10, 64)
		const day = 24 * time.Hour
		if err != nil || n <= 0 || n > (1<<63-1)/int64(day) {
			return 0, fmt.Errorf("invalid day duration")
		}
		return time.Duration(n) * day, nil
	}
	return time.ParseDuration(value)
}
