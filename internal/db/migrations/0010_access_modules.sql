-- Per-subject module denials and free-form tags (docs/modules/access.md §7). A denial removes one panel/module from
-- what the role would otherwise see; a tag is a label, and a few known ones (noVm, noTerminal, …) are shorthand for a
-- denial.
CREATE TABLE access_denials(
  subject_kind TEXT NOT NULL CHECK (subject_kind IN ('user','group')),
  subject TEXT NOT NULL,
  module TEXT NOT NULL,
  PRIMARY KEY (subject_kind, subject, module));

CREATE TABLE access_tags(
  subject_kind TEXT NOT NULL CHECK (subject_kind IN ('user','group')),
  subject TEXT NOT NULL,
  tag TEXT NOT NULL,
  PRIMARY KEY (subject_kind, subject, tag));
