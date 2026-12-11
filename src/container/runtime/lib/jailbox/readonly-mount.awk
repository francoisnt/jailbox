# Read the mount table once. Each mode/target pair gets one result bit.
BEGIN {
    for (i = 2; i < ARGC; i += 2) {
        count++
        expected[count] = ARGV[i]
        target[count] = ARGV[i + 1]
        delete ARGV[i]
        delete ARGV[i + 1]
    }
    for (i = 1; i <= count; i++) {
        next_target[i] = first_target[target[i]]
        first_target[target[i]] = i
        if (expected[i] ~ /^mask-/) masks[++mask_count] = i
    }
}
{
    path = $5
    gsub(/\\040/, " ", path)
    gsub(/\\011/, "\t", path)
    gsub(/\\012/, "\n", path)
    gsub(/\\134/, "\\", path)
    for (j = 1; j <= mask_count; j++) {
        i = masks[j]
        if (index(path, target[i] "/") == 1) invalid[i] = 1
    }
    for (i = first_target[path]; i; i = next_target[i]) {
        found[i]++
        mode = expected[i]
        if (mode == "mask-directory") {
            for (separator = 7; separator <= NF && $separator != "-"; separator++) {}
            if ($6 !~ /(^|,)ro(,|$)/ || $(separator + 1) != "tmpfs") invalid[i] = 1
        } else if (mode != "mask-file") {
            if ($6 !~ ("(^|,)" mode "(,|$)")) invalid[i] = 1
        }
        # A mask must be private, regardless of the project bind propagation.
        if (mode ~ /^mask-/) {
            for (option = 7; option <= NF && $option != "-"; option++)
                if ($option ~ /^(shared|master|propagate_from):/) invalid[i] = 1
        }
    }
}
END {
    for (i = 1; i <= count; i++) printf "%d", (found[i] == 1 && !invalid[i])
    printf "\n"
}
