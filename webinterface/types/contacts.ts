export interface AddressBook {
  ID: number;
  UUID: string;
  Path: string;
  Name: string;
  Description: string;
  CreatedAt: string;
  UpdatedAt: string;
  // Sharing metadata (#53). Note these three are snake_case while the fields
  // above are PascalCase — the backend embeds the raw GORM model and adds these
  // as tagged JSON fields; see the "AddressBook vs Calendar field naming" note
  // in CLAUDE.md. Mirrors what Calendar already exposes.
  /** True when another user shared this book with you (you are not the owner). */
  shared?: boolean;
  /** Your effective access level: 'owner' | 'read-write' | 'read'. */
  permission?: string;
  /**
   * Your "show in birthday calendar" setting (#254): always true for your own
   * books; for a shared one it is yours to change
   * (`PUT /api/v1/addressbooks/:uuid/birthday-calendar`).
   */
  show_in_birthday_calendar?: boolean;
  /** Present only on shared books, so the UI can render "Shared by <name>". */
  owner?: {
    id: string;
    display_name: string;
  };
}

export interface ContactEmail {
  type: string;
  value: string;
  primary?: boolean;
}

export interface ContactPhone {
  type: string;
  value: string;
  primary?: boolean;
}

export interface ContactAddress {
  type: string;
  street?: string;
  city?: string;
  state?: string;
  postal_code?: string;
  country?: string;
}

export interface ContactURL {
  type: string;
  value: string;
}

export interface ContactFormData {
  prefix: string;
  given_name: string;
  middle_name: string;
  family_name: string;
  suffix: string;
  nickname: string;
  organization: string;
  title: string;
  emails: ContactEmail[];
  phones: ContactPhone[];
  addresses: ContactAddress[];
  urls: ContactURL[];
  /**
   * Sent only when the user changed the birthday field (`''` removes it).
   * Absent, the server leaves BDAY byte for byte, so a birthday the picker
   * cannot show (no year: `--0501`, `0000-05-01`) survives an edit.
   */
  birthday?: string;
  /**
   * The contact's whole set of dates, sent only when the user changed one
   * (#274). It carries the birthday as it was read, unless `birthday` is sent.
   */
  dates?: ContactDate[];
  notes: string;
}

export interface Contact {
  id: string;
  addressbook_id: string;
  uid: string;
  etag?: string;
  prefix?: string;
  given_name?: string;
  middle_name?: string;
  family_name?: string;
  suffix?: string;
  nickname?: string;
  formatted_name: string;
  organization?: string;
  title?: string;
  emails?: ContactEmail[];
  phones?: ContactPhone[];
  addresses?: ContactAddress[];
  urls?: ContactURL[];
  birthday?: string;
  /**
   * Every date of the contact, the birthday included (#254). Sending `dates`
   * on a create or update replaces all of them; omit it to leave them alone.
   */
  dates?: ContactDate[];
  notes?: string;
  photo_url?: string;
  created_at: string;
  updated_at: string;
}

/** Reminder choices for contact dates (#254); also the user preferences `birthday_reminder` and `contact_date_reminder`. */
export type ContactDateReminder = 'none' | 'same_day_0900' | 'same_day_0600' | 'day_before_0900';

/** What a contact date is: the vCard's BDAY, its anniversary, or any other date. */
export type ContactDateKind = 'birthday' | 'anniversary' | 'other';

/** One date of a contact (#254). */
export interface ContactDate {
  /** "Birthday", "Anniversary", "Other" or the user's own text. */
  label: string;
  /** `YYYY-MM-DD`, or `--MM-DD` without a year. */
  date: string;
  /** Always set in an answer, "birthday" for at most one date; the label is only text. */
  kind?: ContactDateKind;
  /** Recurs every year (always true for the birthday and without a year). */
  yearly?: boolean;
  /** The date's own reminder, or null for the user's default. */
  reminder?: ContactDateReminder | null;
}

/** One entry of `GET /api/v1/contact-dates/upcoming` (raw JSON, #254). */
export interface UpcomingContactDate {
  contact_id: string;
  name: string;
  address_book_id: string;
  address_book_name: string;
  label: string;
  kind: ContactDateKind;
  /** The stored date: `YYYY-MM-DD` or `--MM-DD`. */
  date: string;
  /** `YYYY-MM-DD`, today included. Feb 29 falls on Feb 28 in other years. */
  next_occurrence: string;
  /** Age turned / years completed that day; null when the year is unknown. */
  years: number | null;
  days_until: number;
}

export interface UpcomingContactDatesResponse {
  dates: UpcomingContactDate[];
  count: number;
  today: string;
  until: string;
  truncated: boolean;
}
