# Save, load and share a rig

A rig (the interface and its stations) is a JSON file; see [Rig file](../reference/rig.md).

## Save

**Configure**, **Save** writes the applied rig to its file; a rig without a file asks for one.
Changes you have not applied yet are applied first.

**Download JSON** downloads the draft as it stands in the page, without applying it.

## Load

- Start the tool with the file: `./pn-device-sim rig.json`.
- Or **Configure**, **Load JSON…**: the file becomes the draft; **Apply** runs it.

## Share

Keep the GSDML files next to the rig: a station's `gsdml` is relative to the rig file's folder,
and uploads in the page go to its `gsdml` folder. Pass the folder on, and the rig runs elsewhere.
When you save the rig to another folder, the tool rewrites the files' paths so that they still
point to the files.

!!! note "GSDML files belong to their manufacturers"
    The tool ships no GSDML files. Pass a manufacturer's file on only as its terms allow.

## When someone else changed the rig

The page knows which rig your draft started from. When the rig was changed elsewhere in the
meantime (another browser, a script), **Apply** asks before it replaces that change.
**Discard changes** goes back to the applied rig.
