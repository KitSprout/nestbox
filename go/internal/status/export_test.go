package status

// PlacesOf is how many fields of a section have a place.
func PlacesOf(section string) int { return len(placements[section]) }
