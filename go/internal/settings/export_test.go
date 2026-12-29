package settings

// ConvertKeys converts a file's text by one key given here, as a later form can
// have it.
func ConvertKeys(src string, f File, name, now string, value func(any) (any, bool)) (string, []Note) {
	k := formerKey{name: name, now: now}
	if value != nil {
		k.value = alone(value)
	}
	return Former{Form: 1}.convertKeys(src, f, []formerKey{k})
}
