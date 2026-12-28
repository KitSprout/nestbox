package settings

// ConvertKeys converts a file's text by one key given here, as a later form can
// have it.
func ConvertKeys(src string, f File, name, now string, value func(any) (any, bool)) (string, []Note) {
	return convertKeys(src, f, []formerKey{{name: name, now: now, value: value}})
}
