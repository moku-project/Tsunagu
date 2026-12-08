-- Chapter sync used to label a chapter's duplicate releases 1, 2, … because the extension's scanlator
-- never reached it. The real name arrives now; clear the made-up labels until the next sync fills it in.
UPDATE chapters SET scanlator = '' WHERE scanlator <> '' AND scanlator NOT GLOB '*[^0-9]*';
