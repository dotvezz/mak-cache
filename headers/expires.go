package headers

import (
	"net/http"
	"time"
)

type Expires time.Time

func (e Expires) String() string {
	var buf [len(http.TimeFormat)]byte
	return string(time.Time(e).UTC().AppendFormat(buf[:0], http.TimeFormat))
}

func (e *Expires) FromString(v string) error {
	t, err := time.Parse(http.TimeFormat, v)
	if err == nil {
		*e = Expires(t)
	}
	return err
}
