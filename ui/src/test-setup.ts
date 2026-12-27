import { configure } from "@testing-library/react";

// The first page of a file can take over a second when every check runs at once.
configure({ asyncUtilTimeout: 5000 });
