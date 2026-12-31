// The site describes the main branch. While main is ahead of the last release, the pages with
// <NextRelease /> say so, and the endpoint map marks the methods the release does not have.
//
// At the release: set `ahead` to false and empty `newMethods`. Nothing else changes.
export const release = { ahead: true, version: 'v2.3.0' };

/** Client methods that `release.version` does not have, as `package.Client.Method`. */
export const newMethods = new Set(release.ahead ? [
  'acquiring.Client.CancelInvoicePartial',
  'acquiring.Client.FinalizeInvoicePartial',
  'business.Client.SaveWebhook',
  'business.Client.SearchSalaryRegistryRecipients',
  'corporate.Client.AuthWithOptions',
  'corporate.Client.CheckAuthStatus',
  'corporate.Client.DeleteWebHook',
  'corporate.Client.Grants',
  'corporate.Client.MonoID',
  'corporate.Client.RegistrationCancel',
  'corporate.Client.Rename',
  'corporate.Client.RenameCancel',
  'corporate.Client.RevokeGrant',
  'corporate.Client.UpdateCompany',
  'personal.Client.CancelPayment',
  'personal.Client.CreatePayment',
  'personal.Client.DeleteWebHook',
  'personal.Client.PaymentStatus',
  'personal.Client.SetWebHookWithFilter',
] : []);

export const note = release.ahead ? {
  uk: `Сайт описує гілку main. Частина функцій, як-от relay для вебхуків, з’явиться в наступному випуску після ${release.version}. Спробувати їх уже зараз: go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2@main`,
  en: `This site describes the main branch. Some functions, such as the webhook relay, come with the next release after ${release.version}. To try them now: go get github.com/OlexiyOdarchuk/go-monobank-sdk/v2@main`,
} : {};
