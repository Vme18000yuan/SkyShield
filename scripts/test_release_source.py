import io
import unittest
import urllib.error
from unittest.mock import Mock, patch

import release_source


class ReleaseSourceTests(unittest.TestCase):
    def test_transient_connection_failure_retries_without_changing_source(self):
        opener = Mock()
        opener.open.side_effect = [urllib.error.URLError("temporary disconnect"), io.BytesIO(b"release")]
        with patch.object(release_source.urllib.request, "build_opener", return_value=opener), patch.object(release_source.time, "sleep"):
            self.assertEqual(release_source.fetch("https://example.test/release", accept="application/json"), b"release")
        self.assertEqual(opener.open.call_count, 2)
        self.assertEqual(opener.open.call_args_list[0].args[0].full_url, opener.open.call_args_list[1].args[0].full_url)

    def test_missing_release_is_not_retried(self):
        opener = Mock()
        opener.open.side_effect = urllib.error.HTTPError("https://example.test/release", 404, "missing", {}, None)
        with patch.object(release_source.urllib.request, "build_opener", return_value=opener), patch.object(release_source.time, "sleep") as sleep:
            with self.assertRaises(urllib.error.HTTPError):
                release_source.fetch("https://example.test/release", accept="application/json")
            sleep.assert_not_called()
        self.assertEqual(opener.open.call_count, 1)

    def test_retries_are_bounded(self):
        opener = Mock()
        opener.open.side_effect = TimeoutError("timeout")
        with patch.object(release_source.urllib.request, "build_opener", return_value=opener), patch.object(release_source.time, "sleep"):
            with self.assertRaises(TimeoutError):
                release_source.fetch("https://example.test/release", accept="application/json")
        self.assertEqual(opener.open.call_count, 3)


if __name__ == "__main__":
    unittest.main()
