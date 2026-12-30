package db

import "strings"

// chunk keeps IN lists under SQLite's argument limit.
const chunk = 500

func InChunks(ids []int64, fn func(in string, args []any) error) error {
	for start := 0; start < len(ids); start += chunk {
		part := ids[start:min(start+chunk, len(ids))]
		args := make([]any, len(part))
		for i, id := range part {
			args[i] = id
		}
		if err := fn(`(?`+strings.Repeat(",?", len(part)-1)+`)`, args); err != nil {
			return err
		}
	}
	return nil
}
