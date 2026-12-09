import { messages } from '@putnami/web';

/**
 * The privacy notice, one message per paragraph or list item. `<code>`,
 * `<em>`, `<mail>` and `<link>` are tags the page renders; a translation
 * keeps them and states the same facts: `test/privacy.test.ts` checks the
 * action names in every catalog, and that every catalog states that only totals
 * are kept and names no retention period.
 */
export default messages('privacy', {
  metaTitle: 'Privacy — Putnami',
  metaDescription:
    'What putnami.dev measures, how visitors are counted without cookies, how long it is kept, and how to object.',
  title: 'Privacy',
  lede: 'This site measures how it is used. It sets no cookie for that, sends nothing to a third party, and asks you for nothing. Here is exactly what happens.',

  controllerTitle: 'Who is responsible',
  controller:
    'Fabien Dumay is the controller for the audience measurement described here. For access, rectification, erasure, or objection, write to <mail>contact@putnami.com</mail>.',

  purposeTitle: 'Why we measure',
  purpose:
    'To see which documentation pages are read, and how often the search palette, the Markdown copy and the CLI download are used. The purpose is to operate and improve this site. We build no advertising profile, and we neither sell nor share this data.',

  collectTitle: 'What we collect',
  collectIntro: 'Each page you open adds one to a total, broken down by:',
  collectRoute: 'the route of the page — the pattern it matches, not its address;',
  collectReferrer:
    'the kind of site you arrived from — a search engine, a social network, another site, this site, or none — and, for any site other than this site, its host name, such as <code>example.com</code>, never the address of its page; and the <code>utm_source</code> and <code>utm_campaign</code> parameters of the address you arrived with;',
  collectVisible:
    'how long the page was visible, and how long the server took to produce it, each added to a distribution per route;',
  collectDevice:
    "your device type — desktop, mobile, tablet or other — and the class of the server's answer, such as success or redirect.",
  actionsIntro: 'Beyond page views, three actions are counted by name, and only these three:',
  actionSearch: '<code>docs_search_open</code> — you opened a documentation page from the search palette;',
  actionCopy: '<code>doc_copy_markdown</code> — you copied a page as Markdown;',
  actionDownload: '<code>cli_download</code> — a CLI artifact was resolved for download through this site.',

  neverTitle: 'What we never collect',
  never:
    'Not your IP address. Not your full browser identification string. Not the address of the page, nor that of the site you came from: both are read to classify your visit, then discarded, and only the host name of a site other than this site is kept, as above. Not what you typed in the search box, nor the contents of any other field. No page title, no token, no e-mail address: a campaign name shaped like one is counted as “other”. This site has no accounts, so nothing here is ever attached to an identity.',

  countedTitle: 'How you are counted',
  counted:
    'No measurement cookie is placed, and you are not counted as a person. Each page view and each action adds one to a total, and nothing links two of them to each other or to you. Your network address is read only while the server answers your request, to limit how many events one client can send, and is never written down.',

  browserTitle: 'What is kept in your browser',
  browserIntro: 'Three things, all first-party, none readable by another site:',
  browserCsrf:
    '<code>_csrf</code>, a cookie that protects form submissions from being forged. It is strictly necessary, carries no identity, and disappears when you close the browser.',
  browserVisit:
    'a visit identifier in <em>session storage</em>, which the measurement script sends with each event. The server does not keep it, and it is erased when the tab closes.',
  browserQueue:
    'a small queue of measurement events in <em>local storage</em>, held until the site confirms it received them. An event sent as a page closes or hides is sent again later, so it is not lost.',

  basisTitle: 'Lawful basis',
  basis:
    'Measuring our own site, on our own servers, without cross-site tracking, is carried out in our legitimate interest in operating it, and falls within the audience-measurement exemption. We therefore do not ask for your consent, and the site works identically whether or not you send an opt-out signal.',

  signalsTitle: 'Opt-out signals',
  signals:
    'If your browser sends <code>Sec-GPC: 1</code> (Global Privacy Control) or <code>DNT: 1</code> (Do Not Track), no measurement cookie is ever placed for you. Since this site places none in the first place, the signals change nothing here — they are honoured all the same.',

  retentionTitle: 'How long we keep it',
  retention:
    'No individual event is kept: each one adds to a total and is gone within seconds. The totals, which identify nobody, are kept with the operating metrics of this site.',

  storageTitle: 'Where it is stored',
  storage:
    'In the metrics of the platform that runs this site, which we operate. The site has no database for it. No third party receives it. Nothing is sent to an analytics service, and the site loads no third-party measurement script.',

  rightsTitle: 'Your rights',
  rights:
    "You may ask for a copy of the data held about you, ask for it to be corrected or erased, or object to this processing. Write to <mail>contact@putnami.com</mail>. Bear in mind what the sections above describe: we hold only totals, and nothing in them can be traced back to you. Clearing this site's browser storage removes the visit identifier and the pending queue at any time.",
  complaint:
    "You may also complain to your national supervisory authority — in France, the CNIL (Commission Nationale de l'Informatique et des Libertés).",

  howTitle: 'How this works',
  how: 'The measurement is <link>a Putnami framework package</link>, running inside this site. What it records, where it lands, and the decisions behind it are documented on that page.',
});
