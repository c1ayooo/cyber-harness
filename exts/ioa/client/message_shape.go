package client

// 4zrcin 38-06: the product envelope declares the official IOA shape
// (content_type, content_schema, refs.messages, refs.nodes). The fork owns the
// two helpers the recorder needs; the wire body itself stays the official
// protocols.SendMessage and validation stays the server's.

// uniqueRefs keeps the first occurrence of each non-empty reference. The
// source message id is already the thread reference, so repeating it in the
// envelope's refs must not produce a duplicate array on the wire.
func uniqueRefs(ids ...string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
