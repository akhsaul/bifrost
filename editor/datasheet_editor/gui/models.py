"""Qt item models for the datasheet editor."""

from __future__ import annotations

import json
from copy import deepcopy
from typing import Any, Callable

from PySide6.QtCore import (
    QAbstractTableModel,
    QModelIndex,
    QObject,
    QSortFilterProxyModel,
    Qt,
    Signal,
)

from ..merge import PARAMS_FIELD

#: Columns in the model list.
COL_ID = 0
COL_PROVIDER = 1
COL_MODE = 2
COL_BASE_MODEL = 3
COL_STATUS = 4
COLUMN_HEADERS = ["Model ID", "Provider", "Mode", "Base model", "Status"]
COLUMN_COUNT = len(COLUMN_HEADERS)

#: Status values shown in the status column.
STATUS_ORIGINAL = "original"
STATUS_OVERRIDDEN = "overridden"
STATUS_ADDED = "added"
STATUS_CONFLICT = "conflict"


class ModelListModel(QAbstractTableModel):
    """Flat, read-only list of every model across both datasets plus the overlay.

    Rows are built once per load. Searchable fields are casefolded up front so
    the filter proxy does not lowercase 12,595 strings per keystroke.
    """

    def __init__(self, parent: QObject | None = None) -> None:
        super().__init__(parent)
        self._rows: list[dict[str, Any]] = []
        self._index: dict[str, int] = {}
        self._providers: list[str] = []
        self._modes: list[str] = []
        self._provider_counts: dict[str, int] = {}
        self._mode_counts: dict[str, int] = {}
        self._proxy: "ModelFilterProxy | None" = None

    def attach_proxy(self, proxy: "ModelFilterProxy") -> None:
        """Register the proxy to detach during a bulk reset. See reset_source."""
        self._proxy = proxy

    def reset_source(self, rows: list[dict[str, Any]]) -> None:
        """Replace all rows with the source temporarily detached from the proxy.

        ``set_rows`` on a model watched by a ``QSortFilterProxyModel`` costs about
        2.4 seconds for 12,595 rows, because the proxy re-maps the whole model
        inside ``endResetModel``. Detaching first drops that to ~28ms; the proxy is
        re-attached immediately afterwards, rebuilding its mapping once.
        """
        if self._proxy is not None:
            self._proxy.setSourceModel(None)
        try:
            self.set_rows(rows)
        finally:
            if self._proxy is not None:
                self._proxy.setSourceModel(self)

    # -- population ------------------------------------------------------- #

    def set_rows(self, rows: list[dict[str, Any]]) -> None:
        self.beginResetModel()
        self._rows = rows
        self._index = {row["id"]: i for i, row in enumerate(rows)}
        self._providers = sorted({r["provider"] for r in rows if r["provider"]})
        self._modes = sorted({r["mode"] for r in rows if r["mode"]})
        self._provider_counts = {}
        for row in rows:
            if row["provider"]:
                self._provider_counts[row["provider"]] = (
                    self._provider_counts.get(row["provider"], 0) + 1
                )
            if row["mode"]:
                self._mode_counts[row["mode"]] = (
                    self._mode_counts.get(row["mode"], 0) + 1
                )
        self.endResetModel()

    # -- accessors -------------------------------------------------------- #

    def row(self, index: int) -> dict[str, Any] | None:
        if 0 <= index < len(self._rows):
            return self._rows[index]
        return None

    def row_for_id(self, model_id: str) -> int:
        return self._index.get(model_id, -1)

    @property
    def providers(self) -> list[tuple[str, int]]:
        return [(p, self._provider_counts[p]) for p in self._providers]

    @property
    def modes(self) -> list[tuple[str, int]]:
        return [(m, self._mode_counts[m]) for m in self._modes]

    def provider_counts(self) -> dict[str, int]:
        return dict(self._provider_counts)

    # -- QAbstractTableModel ---------------------------------------------- #

    def rowCount(self, parent: QModelIndex | None = None) -> int:  # noqa: N802
        # Qt passes an *invalid* QModelIndex() (not None) from C++ when asking
        # for the root count. Testing `is not None` here would make every table
        # report zero rows and leave the filter proxy empty.
        if parent is not None and parent.isValid():
            return 0
        return len(self._rows)

    def columnCount(self, parent: QModelIndex | None = None) -> int:  # noqa: N802
        if parent is not None and parent.isValid():
            return 0
        return COLUMN_COUNT

    def headerData(
        self, section: int, orientation: Qt.Orientation, role: int = Qt.DisplayRole
    ) -> Any:  # noqa: N802
        if role == Qt.DisplayRole and orientation == Qt.Horizontal:
            return COLUMN_HEADERS[section]
        return None

    def data(self, index: QModelIndex, role: int = Qt.DisplayRole) -> Any:
        if not index.isValid():
            return None
        row = self._rows[index.row()]
        col = index.column()

        if role == Qt.DisplayRole:
            if col == COL_STATUS:
                return _status_label(row)
            return row[_COLUMN_FIELDS[col]]

        if role == Qt.ToolTipRole:
            return row["id"] if col == COL_ID else None

        if role == Qt.TextAlignmentRole and col in (COL_ID, COL_BASE_MODEL):
            return int(Qt.AlignLeft | Qt.AlignVCenter)

        if role == Qt.ForegroundRole and col == COL_STATUS:
            return _status_color(row)
        return None


_COLUMN_FIELDS = ("id", "provider", "mode", "base_model", "status")


def _status_label(row: dict[str, Any]) -> str:
    if row.get("status") == STATUS_ADDED:
        return "added"
    if row.get("conflicts"):
        return f"conflict ({row['conflicts']})"
    if row.get("status") == STATUS_OVERRIDDEN:
        return "overridden"
    return ""


def _status_color(row: dict[str, Any]):
    from PySide6.QtGui import QBrush, QColor

    if row.get("status") == STATUS_ADDED:
        return QBrush(QColor("#16a34a"))
    if row.get("conflicts"):
        return QBrush(QColor("#d97706"))
    if row.get("status") == STATUS_OVERRIDDEN:
        return QBrush(QColor("#2563eb"))
    return None


class ModelFilterProxy(QSortFilterProxyModel):
    """Case-insensitive substring search plus provider/mode facets.

    The search is a plain ``contains`` on folded text -- never a regex and never
    a prefix match, so a mid-string fragment like ``sonnet`` finds
    ``claude-3-5-sonnet``.
    """

    def __init__(self, parent: QObject | None = None) -> None:
        super().__init__(parent)
        self._needle = ""
        self._provider_needle = ""
        self._providers: set[str] = set()
        self._modes: set[str] = set()
        self.setDynamicSortFilter(True)

    def set_search(self, text: str) -> None:
        self.set_filters(text, self._provider_needle, self._providers, self._modes)

    def set_provider_search(self, text: str) -> None:
        """Substring match on provider only, independent of the general search."""
        self.set_filters(self._needle, text, self._providers, self._modes)

    def set_providers(self, providers: set[str]) -> None:
        self.set_filters(self._needle, self._provider_needle, providers, self._modes)

    def set_modes(self, modes: set[str]) -> None:
        self.set_filters(self._needle, self._provider_needle, self._providers, modes)

    def set_filters(
        self,
        needle: str,
        provider_needle: str,
        providers: set[str],
        modes: set[str],
    ) -> None:
        """Apply every filter condition at once.

        Two things matter for responsiveness here:

        - **Coalesced.** Each condition set separately triggers its own full
          re-mapping of 12,595 rows; clearing them one by one cost ~8.6s.
        - **Skipped when unchanged.** Clearing filters that are already empty (the
          initial load does exactly that) must not re-map anything, which was
          another ~2.6s of blocked UI for no visible change.
        """
        needle = needle.strip().casefold()
        provider_needle = provider_needle.strip().casefold()
        providers = set(providers)
        modes = set(modes)
        if (
            needle == self._needle
            and provider_needle == self._provider_needle
            and providers == self._providers
            and modes == self._modes
        ):
            return
        self._needle = needle
        self._provider_needle = provider_needle
        self._providers = providers
        self._modes = modes
        self._invalidate()

    def _invalidate(self) -> None:
        """Re-evaluate the filter.

        ``invalidateFilter()`` and ``invalidateRowsFilter()`` are both deprecated
        in Qt 6, leaving only ``invalidate()`` -- which also clears the sort. The
        active sort column and order are captured and re-applied so typing in the
        search box does not throw away the user's chosen column order.
        """
        column = self.sortColumn()
        order = self.sortOrder()
        self.invalidate()
        if column >= 0:
            self.sort(column, order)

    @property
    def needle(self) -> str:
        return self._needle

    @property
    def provider_needle(self) -> str:
        return self._provider_needle

    @property
    def active(self) -> bool:
        return bool(
            self._needle or self._provider_needle or self._providers or self._modes
        )

    def filterAcceptsRow(self, source_row: int, source_parent: QModelIndex) -> bool:  # noqa: N802
        # With nothing filtered, accept without touching the row. This is the
        # initial-load path, and every row lookup here is a Python call across the
        # Qt/C++ boundary -- 12,595 of them measurably slow the first paint.
        if not (
            self._needle or self._provider_needle or self._providers or self._modes
        ):
            return True

        model = self.sourceModel()
        if not isinstance(model, ModelListModel):
            return True
        row = model.row(source_row)
        if row is None:
            return False

        if self._providers and row.get("provider") not in self._providers:
            return False
        if self._modes and row.get("mode") not in self._modes:
            return False
        if (
            self._provider_needle
            and self._provider_needle not in row.get("provider", "").casefold()
        ):
            return False
        if self._needle and self._needle not in row.get("search_blob", ""):
            return False
        return True


class ParamDescriptorModel(QAbstractTableModel):
    """The ``model_parameters`` array of one model, one row per descriptor.

    Holds **copies**. The rows are handed the effective (original + overlay) array
    straight out of the loaded dataset, so storing those dicts by reference meant
    every ``item[key] = value`` in an editor rewrote the original file entry in
    memory -- and since the baseline was then read back from that same object, the
    edit compared equal to itself and was thrown away.

    Editing is routed out through ``on_edit`` rather than mutated silently here, so
    the window stays the one place that decides what an edit means for the overlay.
    """

    COL_ID = 0
    COL_LABEL = 1
    COL_TYPE = 2
    COL_DEFAULT = 3
    COL_RANGE = 4
    HEADERS = ["id", "label", "type", "default", "range"]
    #: Column index -> key. Only two columns are editable, and the exclusions are
    #: deliberate rather than unfinished:
    #:
    #: - ``id`` is the key the merge matches on, so renaming one is "delete and
    #:   add" -- far more often a slip than an intent.
    #: - ``type`` selects which control the playground renders, and it is only
    #:   coherent together with the keys it implies: ``select`` needs ``options``,
    #:   ``number`` needs ``range``, ``array`` needs ``array``. Flipping ``type`` on
    #:   its own leaves a control whose input cannot be satisfied, and Bifrost never
    #:   reads it, so the cell would be editable but wrong. Change it deliberately
    #:   through the Add Field dialog instead.
    #: - ``range`` is a nested object; typing JSON into a one-line cell loses its
    #:   shape silently.
    KEYS = ("id", "label", "type", "default", "range")
    EDITABLE_COLUMNS = (1, 3)
    #: Column -> why it is read-only, shown as a header tooltip.
    COLUMN_NOTES = {
        COL_ID: "Read-only. This is the key descriptors are matched on; renaming one "
        "is really a delete plus an add.",
        COL_TYPE: "Read-only. Selects which control the playground renders and is only "
        "coherent together with the keys it implies (options, range, array), "
        "which this table does not edit.",
        COL_RANGE: "Read-only. A nested object; edit it through Add Parameter Field… so "
        "the shape is checked.",
    }

    def __init__(
        self,
        parent: QObject | None = None,
        on_edit: Callable[[str, str, Any], None] | None = None,
        descriptor_info: Callable[[str], Any] | None = None,
    ) -> None:
        super().__init__(parent)
        self._items: list[dict[str, Any]] = []
        self._on_edit = on_edit
        self._descriptor_info = descriptor_info or (lambda _id: None)

    def set_items(self, items: list[dict[str, Any]]) -> None:
        self.beginResetModel()
        self._items = [deepcopy(i) for i in items if isinstance(i, dict)]
        self.endResetModel()

    def items(self) -> list[dict[str, Any]]:
        return self._items

    def item_at(self, row: int) -> dict[str, Any] | None:
        return self._items[row] if 0 <= row < len(self._items) else None

    def row_for(self, param_id: str) -> int:
        for i, item in enumerate(self._items):
            if item.get("id") == param_id:
                return i
        return -1

    def rowCount(self, parent: QModelIndex | None = None) -> int:  # noqa: N802
        if parent is not None and parent.isValid():
            return 0
        return len(self._items)

    def columnCount(self, parent: QModelIndex | None = None) -> int:  # noqa: N802
        if parent is not None and parent.isValid():
            return 0
        return len(self.HEADERS)

    def headerData(
        self, section: int, orientation: Qt.Orientation, role: int = Qt.DisplayRole
    ) -> Any:  # noqa: N802
        if orientation != Qt.Horizontal:
            return None
        if role == Qt.DisplayRole:
            return self.HEADERS[section]
        if role == Qt.ToolTipRole:
            return self.COLUMN_NOTES.get(section)
        return None

    def data(self, index: QModelIndex, role: int = Qt.DisplayRole) -> Any:
        if not index.isValid():
            return None
        item = self._items[index.row()]
        value = item.get(self.KEYS[index.column()])
        if role == Qt.DisplayRole:
            if isinstance(value, (dict, list)):
                return json.dumps(value, separators=(",", ":"))
            return "" if value is None else str(value)
        if role == Qt.EditRole:
            return value
        if role == Qt.ToolTipRole:
            note = self.COLUMN_NOTES.get(index.column())
            if note:
                return note
            current = item.get("id")
            info = self._descriptor_info(current) if isinstance(current, str) else None
            # The catalog is absent until a load completes, and a parameter can be
            # one no other model publishes, so both are ordinary cases here.
            return getattr(info, "description", None) or None
        return None

    def flags(self, index: QModelIndex) -> Qt.ItemFlag:  # noqa: N802
        base = Qt.ItemIsEnabled | Qt.ItemIsSelectable
        if index.column() in self.EDITABLE_COLUMNS:
            return base | Qt.ItemIsEditable
        return base

    def setData(self, index: QModelIndex, value: Any, role: int = Qt.EditRole) -> bool:  # noqa: N802
        """Accept a cell edit and hand it to the window.

        Without this, Qt's default rejects every edit and the view silently snaps
        the cell back to its DisplayRole value -- the typed number reverts with no
        error and no trace, which is exactly the symptom a typed-in default appeared
        not to stick.
        """
        if role != Qt.EditRole or not index.isValid():
            return False
        column = index.column()
        if column not in self.EDITABLE_COLUMNS:
            return False
        item = self._items[index.row()]
        key = self.KEYS[column]
        parsed = _parse_cell_value(value)
        if parsed == item.get(key):
            return False
        item[key] = parsed
        param_id = item.get("id")
        if isinstance(param_id, str) and self._on_edit is not None:
            self._on_edit(param_id, key, parsed)
        self.dataChanged.emit(index, index)
        return True


def _parse_cell_value(value: Any) -> Any:
    """Coerce a cell's text into the JSON type the key expects.

    ``default`` is typed, so ``32768`` has to land as a number and not the string
    ``"32768"`` -- a quoted default would serialise into the datasheet as a string
    and change what the playground sends.
    """
    if not isinstance(value, str):
        return value
    text = value.strip()
    if not text:
        return None
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        return text


class ChangeListModel(QAbstractTableModel):
    """Merge preview: one row per field-level change."""

    HEADERS = ["Model", "Section", "Field", "Change"]

    def __init__(self, parent: QObject | None = None) -> None:
        super().__init__(parent)
        self._changes: list[Any] = []

    def set_changes(self, changes: list[Any]) -> None:
        self.beginResetModel()
        self._changes = changes
        self.endResetModel()

    def rowCount(self, parent: QModelIndex | None = None) -> int:  # noqa: N802
        if parent is not None and parent.isValid():
            return 0
        return len(self._changes)

    def columnCount(self, parent: QModelIndex | None = None) -> int:  # noqa: N802
        if parent is not None and parent.isValid():
            return 0
        return len(self.HEADERS)

    def headerData(
        self, section: int, orientation: Qt.Orientation, role: int = Qt.DisplayRole
    ) -> Any:  # noqa: N802
        if role == Qt.DisplayRole and orientation == Qt.Horizontal:
            return self.HEADERS[section]
        return None

    def data(self, index: QModelIndex, role: int = Qt.DisplayRole) -> Any:
        if not index.isValid() or role != Qt.DisplayRole:
            return None
        change = self._changes[index.row()]
        col = index.column()
        if col == 0:
            return change.model
        if col == 1:
            return change.section
        if col == 2:
            return change.path
        if col == 3:
            if change.kind == "model_added":
                return f"new model ({len(change.after)} fields)"
            field = change.field_name
            if change.kind == "added":
                return f"= {_compact(change.after, field=field)}"
            return (
                f"{_compact(change.before, field=field)} → "
                f"{_compact(change.after, field=field)}"
            )
        return None


def _compact(value: Any, limit: int = 60, field: str = "") -> str:
    from ..format import format_value

    return format_value(value, field, limit=limit)


def build_rows(
    parameters: dict[str, dict[str, Any]],
    pricing: dict[str, dict[str, Any]],
    overlay: dict[str, dict[str, Any]],
    conflicts: dict[str, list[str]] | None = None,
) -> list[dict[str, Any]]:
    """Flatten both datasets and the overlay into display rows."""
    conflicts = conflicts or {}
    rows: list[dict[str, Any]] = []

    for model_id in sorted(set(parameters) | set(pricing) | set(overlay)):
        params_entry = parameters.get(model_id) or {}
        pricing_entry = pricing.get(model_id) or {}
        sections = overlay.get(model_id) or {}

        # The overlay is the user's edit, so it wins: a model added through the
        # Add Model dialog exists only in the overlay, and reading provider from
        # the originals alone left it blank -- which then kept it out of the
        # provider dropdown and out of provider-based filtering entirely.
        overlay_params = sections.get("parameters") or {}
        overlay_pricing = sections.get("pricing") or {}

        def pick(key: str) -> str:
            for source in (
                overlay_params,
                overlay_pricing,
                params_entry,
                pricing_entry,
            ):
                value = source.get(key)
                if isinstance(value, str) and value:
                    return value
            return ""

        provider = pick("provider")
        mode = pick("mode")
        base_model = pick("base_model")

        if model_id not in parameters and model_id not in pricing:
            status = STATUS_ADDED
        elif sections:
            status = STATUS_OVERRIDDEN
        else:
            status = STATUS_ORIGINAL

        row = {
            "id": model_id,
            "provider": provider,
            "mode": mode,
            "base_model": base_model,
            "status": status,
            "conflicts": len(conflicts.get(model_id, ())),
            "has_params": bool(params_entry),
            "has_pricing": bool(pricing_entry),
            "has_param_array": isinstance(params_entry.get(PARAMS_FIELD), list),
        }
        row["search_blob"] = " ".join(
            (row["id"], row["provider"], row["mode"], row["base_model"])
        ).casefold()
        rows.append(row)

    return rows
