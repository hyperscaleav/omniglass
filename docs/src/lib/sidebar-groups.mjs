// A sidebar group's label is its directory's name in Title Case (#3145):
// health-and-alarms is "Health and Alarms". Starlight's autogenerate labels a
// group by the raw directory name, so the route middleware relabels it, and a
// group overview names its subgroups the same way. A new group needs only a
// directory whose name reads right.

const small = new Set(['and', 'or', 'of', 'the', 'a', 'an', 'in', 'on', 'to', 'for', 'with']);

/** The label of a group directory: health-and-alarms -> Health and Alarms. @param {string} dir */
export function groupLabel(dir) {
  return dir
    .split('-')
    .map((w, i) => (i > 0 && small.has(w) ? w : w.charAt(0).toUpperCase() + w.slice(1)))
    .join(' ');
}

/** A label autogenerate took from a directory name, not from a page or the config. @param {string} label */
export function isDirectoryLabel(label) {
  return /^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(label);
}
