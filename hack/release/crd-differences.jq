# One line per difference between the official CRD ($official) and ours, from the two reports crdify
# gives: $report[0] with the official CRD as the old one, $report[1] with ours as the old one.

# The removed fields of a report, as a set.
def removals:
  [.crdValidation[]? | select(.name == "existingFieldRemoval") | .errors[]? | sub("^removed field : "; "")]
  | map({(.): true}) | add // {};

# Whether the field at this path, or an object above it, is in the set.
def within($set): split(".") as $p | any(range(1; ($p | length) + 1); $set[$p[:.] | join(".")]);

# A removed object lists every field under it; only the topmost says anything.
def topmost: . as $set | keys[] | select((split(".")[:-1] | join(".") | within($set)) | not);

($report[0] | removals) as $theirs
| ($report[1] | removals) as $ours
| ($theirs | topmost | "\($crd) only official: \(.)"),
  ($ours | topmost | "\($crd) only ours: \(.)"),
  ($report[0]
   | (.crdValidation[]? | select(.name != "existingFieldRemoval") | .name as $n | .errors[]?
      | "\($crd) \($n): \(.)"),
     ((.sameVersionValidation[]?, .servedVersionValidation[]?) | .version as $v
      | .propertyComparisons[]? | .property as $p
      # A field only one side has is listed once, above.
      | select("\($v).\($p)" | within($theirs) or within($ours) | not)
      # Descriptions are ours to word.
      | .comparisonResults[]? | select(.name != "description") | .name as $n | .errors[]?
      | "\($crd) \($v) \($p) \($n): \(.)"))
# crdify pads its diffs with non-breaking spaces and orders its lists at random.
| gsub("\u00a0"; " ") | gsub("\\s+"; " ")
| sub("(?<head>: )\\[(?<list>[^][]*)\\]$"; "\(.head)[\(.list | split(" ") | sort | join(" "))]")
