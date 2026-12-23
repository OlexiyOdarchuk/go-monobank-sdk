package mcc

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestCode_Category covers each branch in Category():
// the specific-code overrides (which must take priority over the
// containing range), the broad ranges, and the unknown-fallback.
func TestCode_Category(t *testing.T) {
	tests := map[Code]Category{
		// --- specific-code overrides ---
		// 4829 is in 4000-4799… no, it's actually >4800 so falls in
		// a gap; the override saves it from CategoryUnknown.
		4829: CategoryTransfer,

		// 481x/482x/489x — telecom carve-outs from the 4xxx transport range.
		4812: CategoryTelecom,
		4813: CategoryTelecom,
		4814: CategoryTelecom,
		4816: CategoryTelecom,
		4821: CategoryTelecom,
		4899: CategoryTelecom,

		// 54xx — groceries carve-outs from the 5000-5599 retail range.
		5411: CategoryGroceries,
		5422: CategoryGroceries,
		5441: CategoryGroceries,
		5451: CategoryGroceries,
		5462: CategoryGroceries,
		5499: CategoryGroceries,

		// 55xx + 5983 — fuel carve-outs.
		5541: CategoryFuel,
		5542: CategoryFuel,
		5552: CategoryFuel,
		5983: CategoryFuel,

		// 5811-5814 — restaurants carve-out from 5700-5999 retail.
		5811: CategoryRestaurants,
		5812: CategoryRestaurants,
		5813: CategoryRestaurants,
		5814: CategoryRestaurants,

		// 8398 — charity carve-out from 8300-8999 professional.
		8398: CategoryCharity,

		// --- broad ranges ---
		// Agriculture (1-1499): boundary 1, mid, boundary 1499.
		1:    CategoryAgriculture,
		750:  CategoryAgriculture,
		1499: CategoryAgriculture,

		// Contracted services (1500-2999).
		1500: CategoryContracted,
		2000: CategoryContracted,
		2999: CategoryContracted,

		// Transport — airlines (3000-3299) and car rental (3300-3499).
		3000: CategoryTransport,
		3299: CategoryTransport,
		3300: CategoryTransport,
		3499: CategoryTransport,
		// Lodging (3500-3999) is hotels, NOT transport — the old
		// 3000-3999 catch-all conflated the two.
		3500: CategoryHotels,
		3700: CategoryHotels,
		3999: CategoryHotels,

		// Transport — local (4000-4799), excluding the telecom carve-outs above.
		4000: CategoryTransport,
		4111: CategoryTransport,
		4799: CategoryTransport,

		// Utilities (4900-4999).
		4900: CategoryUtilities,
		4950: CategoryUtilities,
		4999: CategoryUtilities,

		// Retail (5000-5599), excluding grocery/fuel carve-outs.
		5000: CategoryRetail,
		5300: CategoryRetail,
		5599: CategoryRetail,

		// Clothing (5600-5699).
		5600: CategoryClothing,
		5650: CategoryClothing,
		5699: CategoryClothing,

		// Retail again (5700-5999), excluding restaurant carve-outs.
		5700: CategoryRetail,
		5900: CategoryRetail,
		5999: CategoryRetail,

		// Financial (6000-6999).
		6000: CategoryFinancial,
		6500: CategoryFinancial,
		6999: CategoryFinancial,

		// Hotels (7000-7209). 7210-7299 used to be here too; they are personal
		// services now, see TestCode_Category_blocks7000to8199.
		7000: CategoryHotels,
		7100: CategoryHotels,
		7209: CategoryHotels,

		// Entertainment (7800-7999).
		7800: CategoryEntertain,
		7900: CategoryEntertain,
		7999: CategoryEntertain,

		// Health (8000-8099).
		8000: CategoryHealth,
		8011: CategoryHealth,
		8099: CategoryHealth,

		// Education (8200-8299).
		8200: CategoryEducation,
		8211: CategoryEducation,
		8299: CategoryEducation,

		// Professional (8300-8999), excluding the 8398 charity carve-out.
		8300: CategoryProfessional,
		8500: CategoryProfessional,
		8999: CategoryProfessional,

		// Government (9000-9999).
		9000: CategoryGovernment,
		9311: CategoryGovernment,
		9999: CategoryGovernment,

		// --- unknown fallbacks ---
		0:     CategoryUnknown, // below all ranges
		7400:  CategoryUnknown, // empty in the public code lists, between 7399 and 7500
		7499:  CategoryUnknown,
		7700:  CategoryUnknown, // empty in the public code lists, between 7699 and 7800
		7799:  CategoryUnknown,
		10000: CategoryUnknown, // above all ranges
		-1:    CategoryUnknown, // negative
	}
	for code, want := range tests {
		assert.Equalf(t, want, code.Category(), "MCC %d", int(code))
	}
}

// TestCode_Category_specificOverridesRange verifies that the override
// cases for the carve-outs come first — e.g. 5411 is in 5000-5599
// (which would map to Retail) but the specific override puts it in
// Groceries. If someone re-orders Category() and breaks this, the
// regression shows up here.
func TestCode_Category_specificOverridesRange(t *testing.T) {
	// 5411 vs neighbor 5410 (not a carve-out)
	assert.Equal(t, CategoryGroceries, Code(5411).Category())
	assert.Equal(t, CategoryRetail, Code(5410).Category())

	// 5541 vs neighbor 5540
	assert.Equal(t, CategoryFuel, Code(5541).Category())
	assert.Equal(t, CategoryRetail, Code(5540).Category())

	// 8398 vs neighbor 8399
	assert.Equal(t, CategoryCharity, Code(8398).Category())
	assert.Equal(t, CategoryProfessional, Code(8399).Category())
}

// Regression: pharmacies (5912) and adjacent medical codes belong
// to Health, not Retail / Professional. The healthMCC override
// must promote them.
func TestCode_Category_healthOverride(t *testing.T) {
	healthCases := []Code{5912, 5122, 5975, 5976, 8011, 8021, 8043, 8062, 8071, 8099}
	for _, c := range healthCases {
		assert.Equalf(t, CategoryHealth, c.Category(), "MCC %d must be Health", int(c))
	}
}

// Regression: lodging MCCs in 3500-3999 must be Hotels (the old
// 3000-3999 range incorrectly labeled them Transport).
func TestCode_Category_lodgingIsHotels(t *testing.T) {
	for _, c := range []Code{3500, 3501, 3750, 3999} {
		assert.Equalf(t, CategoryHotels, c.Category(), "MCC %d must be Hotels", int(c))
	}
	// Airlines + car-rental remain Transport.
	for _, c := range []Code{3000, 3100, 3299, 3300, 3499} {
		assert.Equalf(t, CategoryTransport, c.Category(), "MCC %d must be Transport", int(c))
	}
}

// 5295 is outside the health overrides, so the 5xxx range decides. It has to
// match monobank-rs: a relay filter on categories runs in both SDKs.
func TestCategory5295IsRetail(t *testing.T) {
	assert.Equal(t, CategoryRetail, Code(5295).Category())
}

// TestCode_Category_blocks7000to8199 pins the blocks that issue #261 filled in.
// Before it, 7210-7299 were Hotels and 7300-7399, 7500-7699 and 8100-8199 were
// Unknown, although the public Visa and Mastercard lists give them codes. Every
// expectation below is the category the Rust SDK gives (monobank-rs,
// crates/monobank-types/src/mcc.rs on the branch types/mcc-gaps, tests
// "personal_services_are_not_lodging" and the ones after it); the codes in the
// rows are copied from those tests. TestCategoryMatchesRust checks all codes, so
// this test is for reading: it says which code stands for which kind of shop.
func TestCode_Category_blocks7000to8199(t *testing.T) {
	tests := []struct {
		name  string
		codes []Code
		want  Category
	}{
		{
			// Rust "personal_services_are_not_lodging", second half: the
			// lodging that stays lodging. 7209 is the last code before the
			// personal services.
			name:  "hotels, timeshares and camps stay Hotels",
			codes: []Code{7000, 7011, 7012, 7032, 7033, 7209},
			want:  CategoryHotels,
		},
		{
			// Rust "personal_services_are_not_lodging", first half: laundry
			// (7210) to funerals (7299), including barbers, photo studios, tax
			// preparation, massage and spas. Issue #261: 7210-7299.
			name:  "personal services are ContractedServices",
			codes: []Code{7210, 7211, 7216, 7217, 7221, 7230, 7251, 7261, 7273, 7276, 7277, 7278, 7296, 7297, 7298, 7299},
			want:  CategoryContracted,
		},
		{
			// Rust "business_services_are_professional_services": advertising,
			// credit reporting, copying, cleaning, employment agencies,
			// computer services, consulting, security, equipment rental.
			// Issue #261: 7300-7399.
			name:  "business services are ProfessionalServices",
			codes: []Code{7300, 7311, 7321, 7332, 7333, 7338, 7339, 7342, 7349, 7361, 7372, 7375, 7379, 7392, 7393, 7394, 7395, 7399},
			want:  CategoryProfessional,
		},
		{
			// Rust "the_new_blocks_end_where_their_neighbours_start": no public
			// list assigns a code in 7400-7499 or 7700-7799, so they stay
			// Unknown. Issue #261 lists the edges.
			name:  "empty blocks stay Unknown",
			codes: []Code{7400, 7450, 7499, 7700, 7750, 7799},
			want:  CategoryUnknown,
		},
		{
			// Rust "vehicle_rental_parking_and_car_services_are_transport":
			// truck stop, car, truck and motor home rental (7511-7519),
			// parking (7523), body shops, tyres, car washes, towing (7549).
			// Issue #261: 7500-7599.
			name:  "vehicle rental, parking and car services are Transport",
			codes: []Code{7500, 7511, 7512, 7513, 7519, 7523, 7531, 7534, 7535, 7538, 7542, 7549, 7599},
			want:  CategoryTransport,
		},
		{
			// Rust "repair_shops_are_contracted_services": electronics (7622),
			// air conditioning, appliances, watches, furniture, welding,
			// other repairs (7699). Issue #261: 7600-7699.
			name:  "repair shops are ContractedServices",
			codes: []Code{7600, 7622, 7623, 7629, 7631, 7641, 7692, 7699},
			want:  CategoryContracted,
		},
		{
			// 7800 is where Entertainment starts, 8099 where Health ends:
			// unchanged by #261, listed in its boundary codes.
			name:  "the neighbours do not move",
			codes: []Code{7800, 7999},
			want:  CategoryEntertain,
		},
		{
			name:  "Health ends at 8099",
			codes: []Code{8000, 8099},
			want:  CategoryHealth,
		},
		{
			// Rust "legal_services_are_professional_services": 8111 is the
			// only assigned code of 8100-8199. Issue #261: 8100-8199.
			name:  "legal services are ProfessionalServices",
			codes: []Code{8100, 8111, 8199},
			want:  CategoryProfessional,
		},
		{
			// Education starts at 8200 as before; the block above it moved.
			name:  "Education starts at 8200",
			codes: []Code{8200, 8299},
			want:  CategoryEducation,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, c := range tt.codes {
				assert.Equalf(t, tt.want, c.Category(), "MCC %d must be %s", int(c), tt.want)
			}
		})
	}
}
