/**
 * The colors a course can carry, on its folder icon. Keys are stored on
 * `course.color`. Clear, saturated tones like the icons beside them.
 */
export const COURSE_COLORS = {
  blue: '#2f7cf6',
  orange: '#f0662a',
  green: '#22a55b',
  lilac: '#8b5cf6',
  yellow: '#e9a800',
  red: '#ee4b3b',
} as const;

export type CourseColor = keyof typeof COURSE_COLORS;

export const courseColor = (key: string | null | undefined) =>
  COURSE_COLORS[(key ?? 'blue') as CourseColor] ?? COURSE_COLORS.blue;

export const LANGUAGES: { code: string; label: string }[] = [
  { code: 'en', label: 'English' },
  { code: 'de', label: 'German' },
  { code: 'fr', label: 'French' },
  { code: 'es', label: 'Spanish' },
  { code: 'it', label: 'Italian' },
  { code: 'nl', label: 'Dutch' },
  { code: 'pt', label: 'Portuguese' },
  { code: 'pl', label: 'Polish' },
  { code: 'tr', label: 'Turkish' },
];

/** The color of a kind of thing in lists and cards: PDFs red, notes blue, LaTeX and homework green, ... */
export const KIND_COLORS = {
  pdf: COURSE_COLORS.red,
  markdown: COURSE_COLORS.blue,
  text: COURSE_COLORS.blue,
  tex: COURSE_COLORS.green,
  homework: COURSE_COLORS.green,
  document: COURSE_COLORS.orange,
  session: COURSE_COLORS.lilac,
  paper: COURSE_COLORS.yellow,
} as const;

export const kindColor = (kind: string) => KIND_COLORS[kind as keyof typeof KIND_COLORS] ?? COURSE_COLORS.blue;
