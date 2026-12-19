package store

import (
	"encoding/json"
	"unicode/utf8"
)

// Import accepts the same bounded page reading from the clipboard and the
// browser extension. Save binds it to the account already configured locally.
func (p *Pages) Import(raw []byte) error {
	if len(raw) > 4096 {
		return ErrTooLarge
	}
	var reading Reading
	if !utf8.Valid(raw) || json.Unmarshal(raw, &reading) != nil {
		return ErrInvalid
	}
	_, err := p.Save(reading)
	return err
}
