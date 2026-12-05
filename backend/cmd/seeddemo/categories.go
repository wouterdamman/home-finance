package main

import "fmt"

// categorySpec describes one of the ~15 invented expense categories.
// "Other" is the deliberately overstuffed catch-all and is handled
// separately in budget.go (its transactions use inconsistent spellings
// rather than this pool).
type categorySpec struct {
	name               string
	parent             string // "" if top-level
	isItemized         bool
	tracksTransactions bool
	monthlyBudget      int64 // baseline for budget_lines.amount_cents
	descriptions       []string
	txPerMonthMin      int
	txPerMonthMax      int
}

func categorySpecs() []categorySpec {
	return []categorySpec{
		{name: "Groceries", tracksTransactions: true, monthlyBudget: 55000,
			descriptions:  []string{"Main Street Groceries", "Riverside Market", "Lidl", "Plus supermarket", "Village Supermarket"},
			txPerMonthMin: 5, txPerMonthMax: 10},
		{name: "Online groceries", parent: "Groceries", tracksTransactions: true, monthlyBudget: 15000,
			descriptions:  []string{"Picnic", "Main Street delivery", "Gorillas", "QuickMart"},
			txPerMonthMin: 2, txPerMonthMax: 6},
		{name: "Housing costs", monthlyBudget: 140000,
			descriptions:  []string{"Rent", "Mortgage", "Water board tax", "Municipal taxes"},
			txPerMonthMin: 1, txPerMonthMax: 3},
		{name: "Energy", monthlyBudget: 18000,
			descriptions:  []string{"Energy supplier advance", "Gas bill", "Electricity bill"},
			txPerMonthMin: 1, txPerMonthMax: 3},
		{name: "Insurance", monthlyBudget: 22000,
			descriptions:  []string{"Health insurance", "Contents insurance", "Car insurance", "Travel insurance"},
			txPerMonthMin: 1, txPerMonthMax: 3},
		{name: "Subscriptions", isItemized: true, tracksTransactions: true, monthlyBudget: 9000,
			descriptions:  []string{"Netflix", "Spotify", "Disney+", "VideoStream", "Newspaper subscription"},
			txPerMonthMin: 3, txPerMonthMax: 7},
		{name: "Personal care", isItemized: true, tracksTransactions: true, monthlyBudget: 12000,
			descriptions:  []string{"Hairdresser", "Drugstore", "Dentist", "Physiotherapist"},
			txPerMonthMin: 2, txPerMonthMax: 6},
		{name: "Clothing", monthlyBudget: 8000,
			descriptions:  []string{"H&M", "Zara", "Zalando", "Shoe store"},
			txPerMonthMin: 1, txPerMonthMax: 4},
		{name: "Going out", tracksTransactions: true, monthlyBudget: 15000,
			descriptions:  []string{"Restaurant", "Cafe", "Cinema", "Theme park"},
			txPerMonthMin: 4, txPerMonthMax: 9},
		{name: "Transport", tracksTransactions: true, monthlyBudget: 20000,
			descriptions:  []string{"Fuel", "Train ticket", "Parking", "Vehicle inspection", "Car wash"},
			txPerMonthMin: 5, txPerMonthMax: 10},
		{name: "Holidays", monthlyBudget: 25000,
			descriptions:  []string{"Flight tickets", "Hotel", "Holiday cottage", "Extra travel insurance"},
			txPerMonthMin: 0, txPerMonthMax: 3},
		{name: "Gifts", tracksTransactions: true, monthlyBudget: 6000,
			descriptions:  []string{"Birthday gift", "Winter holiday gift", "Christmas gift", "Flowers"},
			txPerMonthMin: 1, txPerMonthMax: 4},
		{name: "Household", tracksTransactions: true, monthlyBudget: 9000,
			descriptions:  []string{"Hardware store", "Household bargain store", "IKEA", "Home goods store"},
			txPerMonthMin: 2, txPerMonthMax: 6},
		{name: "Home maintenance", monthlyBudget: 10000,
			descriptions:  []string{"Plumber", "Painter", "Gardener", "Roof repair"},
			txPerMonthMin: 0, txPerMonthMax: 3},
		{name: "Other", tracksTransactions: true, monthlyBudget: 40000,
			txPerMonthMin: 0, txPerMonthMax: 0}, // Other's transaction volume is driven separately, see budget.go
	}
}

// seedCategories inserts all categories (parent before child, so parent_id
// is known) plus a couple of category_aliases rows nesting an import-style
// header under the "Groceries" parent.
func (s *seeder) seedCategories() error {
	s.categoryID = make(map[string]int64)
	s.catSpecs = categorySpecs()

	// Two passes: top-level categories first, then children, so parent_id is
	// always available by the time a child is inserted.
	order := 0
	for _, spec := range s.catSpecs {
		if spec.parent != "" {
			continue
		}
		id, err := s.scanID(
			`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order)
			 VALUES ($1,$2,$3,$4) RETURNING id`,
			spec.name, spec.monthlyBudget, spec.isItemized, order,
		)
		if err != nil {
			return fmt.Errorf("insert category %q: %w", spec.name, err)
		}
		s.categoryID[spec.name] = id
		order++
	}
	for _, spec := range s.catSpecs {
		if spec.parent == "" {
			continue
		}
		parentID, ok := s.categoryID[spec.parent]
		if !ok {
			return fmt.Errorf("category %q references unknown parent %q", spec.name, spec.parent)
		}
		id, err := s.scanID(
			`INSERT INTO categories (name, default_amount_cents, is_itemized, sort_order, parent_id)
			 VALUES ($1,$2,$3,$4,$5) RETURNING id`,
			spec.name, spec.monthlyBudget, spec.isItemized, order, parentID,
		)
		if err != nil {
			return fmt.Errorf("insert category %q: %w", spec.name, err)
		}
		s.categoryID[spec.name] = id
		order++
	}

	aliases := []struct {
		alias  string
		parent string
	}{
		{"Online Bank", "Groceries"},
		{"Main Street Delivery", "Groceries"},
	}
	for _, a := range aliases {
		if _, err := s.tx.Exec(s.ctx,
			`INSERT INTO category_aliases (alias_name, parent_category_id) VALUES ($1,$2)`,
			a.alias, s.categoryID[a.parent],
		); err != nil {
			return fmt.Errorf("insert category_alias %q: %w", a.alias, err)
		}
	}
	return nil
}
