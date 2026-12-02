## MODIFIED Requirements

### Requirement: The index states the wire facts a reader needs first

The blockquote summary SHALL state the default reply shape, how RESP3 is
selected, and how the reply's shape depends on the command and the number of
items sent: `EMB` and `EMB.MULTI` reply one bulk string for one text and an array
for several, while the image commands reply a keyed map per image.

#### Scenario: A reader knows what the reply looks like before fetching

- **WHEN** the blockquote summary is read
- **THEN** it says which reply shape is the default, how RESP3 is selected, and that text replies follow the number of texts sent while image replies are keyed maps

### Requirement: The index is a map, not a copy of the reference

Command grammar, the command inventory, configuration keys and the scripting host
API SHALL remain in the pages the index links, and the file MUST NOT restate them
or enumerate the commands it does not own.

#### Scenario: The reference changes

- **WHEN** a command, a configuration key or a host-API entry changes
- **THEN** the index needs no edit, because it links the page that owns the change rather than restating it

#### Scenario: The command inventory is not duplicated

- **WHEN** the index is reviewed for its command coverage
- **THEN** it names the reference that carries the inventory instead of listing commands, so a command added or removed never edits the index
