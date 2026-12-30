package decl

// ListPage is a page of the settings menu for a key whose value is a list in which the
// order counts. The menu knows nothing of the items: it asks the operation what to show,
// has it make each change, and holds the list as the text the settings file has.
type ListPage struct {
	Op    string // answers ListAsk with ListShown
	Label string // the page's name, which its row in the menu has too
	Host  string // what the host's list is, before what is said of it
}

// ListAsk asks for a list as the menu holds it, with one change made of it.
type ListAsk struct {
	Key    string `json:"key"`
	Folder string `json:"folder,omitempty"`
	// List is the list as TOML text; "" where the folder has none of its own, so that
	// Host counts, the host's as it would be then.
	List string  `json:"list"`
	Host string  `json:"host"`
	Do   *ListDo `json:"do,omitempty"`
}

// The changes of a list.
const (
	ListMove = "move" // the item goes to the place To
	ListDrop = "drop"
	ListAdd  = "add" // a new one goes last
	ListSet  = "set" // Field gets Values
)

// ListDo is one change of the item with the index Item.
type ListDo struct {
	What   string   `json:"what"`
	Item   int      `json:"item"`
	To     int      `json:"to,omitempty"`
	Field  string   `json:"field,omitempty"`
	Values []string `json:"values,omitempty"`
}

// ListShown is the list as it is then.
type ListShown struct {
	List  string     `json:"list" doc:"the list as TOML text; empty where the folder has none of its own"`
	Items []ListItem `json:"items" doc:"its items, or those of the host's list where it has none"`
	// About is what the page says above the items.
	About string `json:"about" doc:"what there is to know of the whole list"`
	// Says is what the list does that the one in force does not.
	Says []string `json:"says,omitempty" doc:"what the changes do, in sentences"`
	// Refused is why the change asked for was not made; the rest is as before then.
	Refused string `json:"refused,omitempty" doc:"why the change was not made"`
}

// ListItem is an item in words.
type ListItem struct {
	Name string `json:"name" doc:"what it is for"`
	// Tail follows the name on its line and stays where the line is too long.
	Tail  string    `json:"tail" doc:"how, when and where"`
	Marks []string  `json:"marks,omitempty" doc:"why it does nothing, or less than it says"`
	Says  []string  `json:"says,omitempty" doc:"what it does, in sentences"`
	Rows  []ListRow `json:"rows" doc:"the rows of its page"`
}

// ListRow is one field of an item on its page.
type ListRow struct {
	Field string `json:"field" doc:"the field"`
	Label string `json:"label" doc:"its row's name"`
	Value string `json:"value" doc:"its value in words"`
	About string `json:"about,omitempty" doc:"what it is"`
	// Notes are said while the row is the chosen one.
	Notes []string `json:"notes,omitempty" doc:"what there is to know of the value"`
	// Many has any number of the choices ticked; else one is picked. Without
	// choices the value is typed.
	Many    bool         `json:"many,omitempty" doc:"whether several choices can be ticked"`
	Choices []ListChoice `json:"choices,omitempty" doc:"what it is chosen from"`
	Chosen  []string     `json:"chosen,omitempty" doc:"the values of the choices that count now"`
	// Typed has a text typed: the value of a row without choices, or with Many a
	// further one to tick.
	Typed *ListTyped `json:"typed,omitempty" doc:"what is typed"`
}

// ListChoice is one choice of a row. With Typed it needs a text, which follows its value.
type ListChoice struct {
	Value string     `json:"value" doc:"what is given back"`
	Label string     `json:"label" doc:"the choice in words"`
	About string     `json:"about,omitempty" doc:"what it does"`
	Typed *ListTyped `json:"typed,omitempty" doc:"what is typed for it"`
}

// ListTyped is a text to be typed.
type ListTyped struct {
	Label string `json:"label" doc:"the question"`
	About string `json:"about,omitempty" doc:"what fits"`
	Text  string `json:"text,omitempty" doc:"what is there to begin with"`
	Empty string `json:"empty,omitempty" doc:"what an empty text means; without it one is needed"`
}

// Pick has the choice of the value count, with its label as the row's value.
func (r *ListRow) Pick(value string) {
	r.Chosen, r.Value = []string{value}, value
	for _, c := range r.Choices {
		if c.Value == value {
			r.Value = c.Label
		}
	}
}

// AsIs has a value count that the row does not offer: it stands first among the choices,
// until another one is picked.
func (r *ListRow) AsIs(value, label string) {
	r.Choices = append([]ListChoice{{Value: value, Label: label}}, r.Choices...)
	r.Pick(value)
}
