// Package mcc provides typed helpers for ISO 18245 Merchant Category
// Codes that arrive in statement payloads. Mono ships a bare int;
// [Code.Category] groups it into a bucket you actually want to see
// in reports (Groceries vs Restaurants, Fuel vs Transport, etc.).
package mcc

// Code is an ISO 18245 Merchant Category Code. Statement transactions
// carry it in the Transaction.MCC and Transaction.OriginalMCC fields.
type Code int

// Category is the top-level group an MCC belongs to. The granularity
// is chosen pragmatically for PFM reports: separate Groceries / Fuel
// / Restaurants instead of a single generic "Retail".
type Category string

// Known categories. The list is non-exhaustive — extend as needed.
const (
	CategoryUnknown      Category = "Unknown"
	CategoryAgriculture  Category = "Agriculture"
	CategoryContracted   Category = "ContractedServices"
	CategoryTransport    Category = "Transport"
	CategoryFuel         Category = "Fuel"
	CategoryUtilities    Category = "Utilities"
	CategoryRetail       Category = "Retail"
	CategoryGroceries    Category = "Groceries"
	CategoryClothing     Category = "Clothing"
	CategoryEntertain    Category = "Entertainment"
	CategoryRestaurants  Category = "Restaurants"
	CategoryHotels       Category = "Hotels"
	CategoryHealth       Category = "Health"
	CategoryEducation    Category = "Education"
	CategoryProfessional Category = "ProfessionalServices"
	CategoryFinancial    Category = "Financial"
	CategoryTransfer     Category = "MoneyTransfer"
	CategoryGovernment   Category = "Government"
	CategoryTelecom      Category = "Telecom"
	CategoryCharity      Category = "Charity"
)

// healthMCC overrides codes that the broad ISO 18245 ranges would
// place in Retail or Professional, but which in practice belong to
// Health (pharmacies, optical, drug-related retail, doctors).
var healthMCC = map[Code]struct{}{
	5122: {}, // drugs / pharmaceutical wholesale
	5292: {}, // cosmetic/beauty supply (drugstore-adjacent)
	5912: {}, // drug stores / pharmacies
	5975: {}, // hearing aids
	5976: {}, // orthopedic goods
	8011: {}, // doctors
	8021: {}, // dentists
	8031: {}, // osteopaths
	8041: {}, // chiropractors
	8042: {}, // optometrists / ophthalmologists
	8043: {}, // opticians / optical goods
	8044: {}, // optical goods + eyeglasses
	8049: {}, // podiatrists / chiropodists
	8050: {}, // nursing / personal care
	8062: {}, // hospitals
	8071: {}, // medical / dental labs
	8099: {}, // medical services, not elsewhere classified
}

// Category returns the high-level bucket for an MCC per the ISO 18245
// range tables. Unknown codes return [CategoryUnknown].
//
// Specific codes (for example 5411 — grocery stores) are matched
// before the range that contains them (first-match wins), so
// grocery does not get bucketed as generic Retail. The healthMCC
// override table promotes pharmacies, opticians, doctors, hospitals
// etc. from generic Retail/Professional to [CategoryHealth].
//
// The groups, by code:
//
//   - 1-1499: [CategoryAgriculture]
//   - 1500-2999, 7210-7299 (laundry, barbers, funerals) and 7600-7699
//     (repair shops): [CategoryContracted]
//   - 3000-3299 (airlines), 3300-3499 (car rental), 4000-4799 and
//     7500-7599 (vehicle rental, parking, car services): [CategoryTransport]
//   - 3500-3999 (lodging) and 7000-7209 (hotels, timeshares, camps):
//     [CategoryHotels]
//   - 4812, 4813, 4814, 4816, 4821, 4899: [CategoryTelecom]
//   - 4829: [CategoryTransfer]
//   - 4900-4999: [CategoryUtilities]
//   - 5000-5599 and 5700-5999, except the rows below: [CategoryRetail]
//   - 5411, 5422, 5441, 5451, 5462, 5499: [CategoryGroceries]
//   - 5541, 5542, 5552, 5983: [CategoryFuel]
//   - 5600-5699: [CategoryClothing]
//   - 5811-5814: [CategoryRestaurants]
//   - 6000-6999: [CategoryFinancial]
//   - 7800-7999: [CategoryEntertain]
//   - 8000-8099, and 5122, 5292, 5912, 5975, 5976 from the retail range:
//     [CategoryHealth]
//   - 8200-8299: [CategoryEducation]
//   - 7300-7399 (business services), 8100-8199 (legal services) and
//     8300-8999 except 8398: [CategoryProfessional]
//   - 8398: [CategoryCharity]
//   - 9000-9999: [CategoryGovernment]
//   - everything else, including 0, 4800-4899 not listed above, 7400-7499,
//     7700-7799, 10000 and up, and negative values: [CategoryUnknown]
//
// The table is the same as monobank-rs's Mcc::category: the relay/1 event
// filter matches on these names, so a change here is made in both SDKs, and
// TestCategoryMatchesRust compares the two code by code.
func (c Code) Category() Category {
	if _, ok := healthMCC[c]; ok {
		return CategoryHealth
	}
	switch {
	// --- specific codes that override their containing range ---
	case c == 4829:
		return CategoryTransfer
	case c == 4812, c == 4813, c == 4814, c == 4816, c == 4821, c == 4899:
		return CategoryTelecom
	case c == 5411, c == 5422, c == 5441, c == 5451, c == 5462, c == 5499:
		return CategoryGroceries
	case c == 5541, c == 5542, c == 5552, c == 5983:
		return CategoryFuel
	case c >= 5811 && c <= 5814:
		return CategoryRestaurants
	case c == 8398:
		return CategoryCharity

	// --- broad ranges ---
	case c >= 1 && c <= 1499:
		return CategoryAgriculture
	case c >= 1500 && c <= 2999:
		return CategoryContracted
	// 3000-3299: airlines; 3300-3499: car rental — both Transport.
	case c >= 3000 && c <= 3499:
		return CategoryTransport
	// 3500-3999: lodging (hotels, motels, resorts).
	case c >= 3500 && c <= 3999:
		return CategoryHotels
	case c >= 4000 && c <= 4799:
		return CategoryTransport
	case c >= 4900 && c <= 4999:
		return CategoryUtilities
	case c >= 5000 && c <= 5599:
		return CategoryRetail
	case c >= 5600 && c <= 5699:
		return CategoryClothing
	case c >= 5700 && c <= 5999:
		return CategoryRetail
	case c >= 6000 && c <= 6999:
		return CategoryFinancial
	// 7000-7209: hotels (7011), timeshares, camps.
	case c >= 7000 && c <= 7209:
		return CategoryHotels
	// 7210-7299: laundry, barbers, photo studios, funerals.
	case c >= 7210 && c <= 7299:
		return CategoryContracted
	// 7300-7399: advertising, computer services, consulting, equipment rental.
	case c >= 7300 && c <= 7399:
		return CategoryProfessional
	// 7400-7499 and 7700-7799 have no code in the public lists: Unknown.
	// 7500-7599: vehicle rental (7512), parking (7523), car wash, towing.
	case c >= 7500 && c <= 7599:
		return CategoryTransport
	// 7600-7699: repair shops.
	case c >= 7600 && c <= 7699:
		return CategoryContracted
	case c >= 7800 && c <= 7999:
		return CategoryEntertain
	case c >= 8000 && c <= 8099:
		return CategoryHealth
	// 8100-8199: legal services (8111 is the only assigned code).
	case c >= 8100 && c <= 8199:
		return CategoryProfessional
	case c >= 8200 && c <= 8299:
		return CategoryEducation
	case c >= 8300 && c <= 8999:
		return CategoryProfessional
	case c >= 9000 && c <= 9999:
		return CategoryGovernment
	}
	return CategoryUnknown
}
