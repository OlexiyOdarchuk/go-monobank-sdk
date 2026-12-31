// The two ways to take money with monobank, shown together by <TwoWays /> and in llms-full.txt.
// A jar is for fundraising; goods and services go through acquiring.
export const twoWays = {
  uk: [
    {
      slug: 'guides/personal/jar-payments',
      title: 'Приймати оплату на банку',
      description: 'Для благодійного збору: квитки на подію, ярмарок, аукціон, продаж речей на користь збору. Посилання із сумою й кодом у коментарі, підтвердження через вебхук або виписку.',
    },
    {
      slug: 'guides/acquiring/accept-payment',
      title: 'Приймати оплату як ФОП чи компанія',
      description: 'Для товарів і послуг: еквайринг із рахунком, сторінкою оплати, вебхуком і поверненнями. З тестовим токеном гроші не списуються.',
    },
  ],
  en: [
    {
      slug: 'guides/personal/jar-payments',
      title: 'Take payments into a jar',
      description: 'For a charity fundraiser: event tickets, a fair, an auction, things sold for the cause. A link with the amount and a code in the comment, confirmed by a webhook or the statement.',
    },
    {
      slug: 'guides/acquiring/accept-payment',
      title: 'Take payments as a business',
      description: 'For goods and services: acquiring with an invoice, a payment page, a webhook and refunds. With a test token no money is taken.',
    },
  ],
};
