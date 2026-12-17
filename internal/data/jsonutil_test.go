package data

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

type pgxTx = pgx.Tx

func uuidOf(s string) uuid.UUID { return uuid.MustParse(s) }

func errorsIsCancelled(err error) bool { return errors.Is(err, ErrJobCancelled) }
