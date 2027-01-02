import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import field_mask_pb2 as _field_mask_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import profile_pb2 as _profile_pb2
from nopacs.v1 import rejection_pb2 as _rejection_pb2
from nopacs.v1 import sender_pb2 as _sender_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class JoinUnknown(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    JOIN_UNKNOWN_UNSPECIFIED: _ClassVar[JoinUnknown]
    JOIN_UNKNOWN_REFUSE: _ClassVar[JoinUnknown]
    JOIN_UNKNOWN_NEW_STUDY: _ClassVar[JoinUnknown]

class DefaceMode(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    DEFACE_MODE_UNSPECIFIED: _ClassVar[DefaceMode]
    DEFACE_MODE_OFF: _ClassVar[DefaceMode]
    DEFACE_MODE_ON: _ClassVar[DefaceMode]
    DEFACE_MODE_REQUIRED: _ClassVar[DefaceMode]

class ImportLayout(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    IMPORT_LAYOUT_UNSPECIFIED: _ClassVar[ImportLayout]
    IMPORT_LAYOUT_PLAIN: _ClassVar[ImportLayout]
    IMPORT_LAYOUT_PATTERN: _ClassVar[ImportLayout]
    IMPORT_LAYOUT_DICOMDIR: _ClassVar[ImportLayout]

class ReceiverState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    RECEIVER_STATE_UNSPECIFIED: _ClassVar[ReceiverState]
    RECEIVER_STATE_STARTING: _ClassVar[ReceiverState]
    RECEIVER_STATE_UP: _ClassVar[ReceiverState]
    RECEIVER_STATE_DOWN: _ClassVar[ReceiverState]
    RECEIVER_STATE_IDLE: _ClassVar[ReceiverState]

class ReceiverDownReason(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    RECEIVER_DOWN_REASON_UNSPECIFIED: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_DISABLED: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_ADDRESS_IN_USE: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_PERMISSION_DENIED: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_ADDRESS_NOT_AVAILABLE: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_TLS: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_NEARLY_FULL: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_TENANT_NOT_READY: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_STOPPING: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_OTHER: _ClassVar[ReceiverDownReason]
    RECEIVER_DOWN_REASON_INCOMING_LIMIT: _ClassVar[ReceiverDownReason]

class ReceiverCheckStep(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    RECEIVER_CHECK_STEP_UNSPECIFIED: _ClassVar[ReceiverCheckStep]
    RECEIVER_CHECK_STEP_PORT: _ClassVar[ReceiverCheckStep]
    RECEIVER_CHECK_STEP_TLS: _ClassVar[ReceiverCheckStep]
    RECEIVER_CHECK_STEP_PROFILE: _ClassVar[ReceiverCheckStep]

class ReceiverCheckOutcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    RECEIVER_CHECK_OUTCOME_UNSPECIFIED: _ClassVar[ReceiverCheckOutcome]
    RECEIVER_CHECK_OUTCOME_PASSED: _ClassVar[ReceiverCheckOutcome]
    RECEIVER_CHECK_OUTCOME_FAILED: _ClassVar[ReceiverCheckOutcome]
    RECEIVER_CHECK_OUTCOME_SKIPPED: _ClassVar[ReceiverCheckOutcome]
JOIN_UNKNOWN_UNSPECIFIED: JoinUnknown
JOIN_UNKNOWN_REFUSE: JoinUnknown
JOIN_UNKNOWN_NEW_STUDY: JoinUnknown
DEFACE_MODE_UNSPECIFIED: DefaceMode
DEFACE_MODE_OFF: DefaceMode
DEFACE_MODE_ON: DefaceMode
DEFACE_MODE_REQUIRED: DefaceMode
IMPORT_LAYOUT_UNSPECIFIED: ImportLayout
IMPORT_LAYOUT_PLAIN: ImportLayout
IMPORT_LAYOUT_PATTERN: ImportLayout
IMPORT_LAYOUT_DICOMDIR: ImportLayout
RECEIVER_STATE_UNSPECIFIED: ReceiverState
RECEIVER_STATE_STARTING: ReceiverState
RECEIVER_STATE_UP: ReceiverState
RECEIVER_STATE_DOWN: ReceiverState
RECEIVER_STATE_IDLE: ReceiverState
RECEIVER_DOWN_REASON_UNSPECIFIED: ReceiverDownReason
RECEIVER_DOWN_REASON_DISABLED: ReceiverDownReason
RECEIVER_DOWN_REASON_ADDRESS_IN_USE: ReceiverDownReason
RECEIVER_DOWN_REASON_PERMISSION_DENIED: ReceiverDownReason
RECEIVER_DOWN_REASON_ADDRESS_NOT_AVAILABLE: ReceiverDownReason
RECEIVER_DOWN_REASON_TLS: ReceiverDownReason
RECEIVER_DOWN_REASON_NEARLY_FULL: ReceiverDownReason
RECEIVER_DOWN_REASON_TENANT_NOT_READY: ReceiverDownReason
RECEIVER_DOWN_REASON_STOPPING: ReceiverDownReason
RECEIVER_DOWN_REASON_OTHER: ReceiverDownReason
RECEIVER_DOWN_REASON_INCOMING_LIMIT: ReceiverDownReason
RECEIVER_CHECK_STEP_UNSPECIFIED: ReceiverCheckStep
RECEIVER_CHECK_STEP_PORT: ReceiverCheckStep
RECEIVER_CHECK_STEP_TLS: ReceiverCheckStep
RECEIVER_CHECK_STEP_PROFILE: ReceiverCheckStep
RECEIVER_CHECK_OUTCOME_UNSPECIFIED: ReceiverCheckOutcome
RECEIVER_CHECK_OUTCOME_PASSED: ReceiverCheckOutcome
RECEIVER_CHECK_OUTCOME_FAILED: ReceiverCheckOutcome
RECEIVER_CHECK_OUTCOME_SKIPPED: ReceiverCheckOutcome

class Receiver(_message.Message):
    __slots__ = ("name", "dimse", "stow", "importer", "job", "enabled", "storage", "naming", "namespace", "quiet_period", "max_open_time", "max_file_bytes", "health", "refused_lately", "create_time", "update_time", "etag", "forward_to", "as_received", "profile", "routing", "rule_set_version", "deface", "join_archived", "join_unknown", "accept_given_labels")
    NAME_FIELD_NUMBER: _ClassVar[int]
    DIMSE_FIELD_NUMBER: _ClassVar[int]
    STOW_FIELD_NUMBER: _ClassVar[int]
    IMPORTER_FIELD_NUMBER: _ClassVar[int]
    JOB_FIELD_NUMBER: _ClassVar[int]
    ENABLED_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    NAMING_FIELD_NUMBER: _ClassVar[int]
    NAMESPACE_FIELD_NUMBER: _ClassVar[int]
    QUIET_PERIOD_FIELD_NUMBER: _ClassVar[int]
    MAX_OPEN_TIME_FIELD_NUMBER: _ClassVar[int]
    MAX_FILE_BYTES_FIELD_NUMBER: _ClassVar[int]
    HEALTH_FIELD_NUMBER: _ClassVar[int]
    REFUSED_LATELY_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    FORWARD_TO_FIELD_NUMBER: _ClassVar[int]
    AS_RECEIVED_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    ROUTING_FIELD_NUMBER: _ClassVar[int]
    RULE_SET_VERSION_FIELD_NUMBER: _ClassVar[int]
    DEFACE_FIELD_NUMBER: _ClassVar[int]
    JOIN_ARCHIVED_FIELD_NUMBER: _ClassVar[int]
    JOIN_UNKNOWN_FIELD_NUMBER: _ClassVar[int]
    ACCEPT_GIVEN_LABELS_FIELD_NUMBER: _ClassVar[int]
    name: str
    dimse: DimseReceiver
    stow: StowReceiver
    importer: ImportReceiver
    job: JobReceiver
    enabled: bool
    storage: str
    naming: NamingRule
    namespace: str
    quiet_period: _duration_pb2.Duration
    max_open_time: _duration_pb2.Duration
    max_file_bytes: int
    health: ReceiverHealth
    refused_lately: RefusedCaller
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    etag: str
    forward_to: _containers.RepeatedScalarFieldContainer[str]
    as_received: AsReceived
    profile: ProfileVersionRef
    routing: ReceiverRouting
    rule_set_version: int
    deface: DefaceMode
    join_archived: bool
    join_unknown: JoinUnknown
    accept_given_labels: bool
    def __init__(self, name: _Optional[str] = ..., dimse: _Optional[_Union[DimseReceiver, _Mapping]] = ..., stow: _Optional[_Union[StowReceiver, _Mapping]] = ..., importer: _Optional[_Union[ImportReceiver, _Mapping]] = ..., job: _Optional[_Union[JobReceiver, _Mapping]] = ..., enabled: _Optional[bool] = ..., storage: _Optional[str] = ..., naming: _Optional[_Union[NamingRule, _Mapping]] = ..., namespace: _Optional[str] = ..., quiet_period: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., max_open_time: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., max_file_bytes: _Optional[int] = ..., health: _Optional[_Union[ReceiverHealth, _Mapping]] = ..., refused_lately: _Optional[_Union[RefusedCaller, _Mapping]] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ..., forward_to: _Optional[_Iterable[str]] = ..., as_received: _Optional[_Union[AsReceived, _Mapping]] = ..., profile: _Optional[_Union[ProfileVersionRef, _Mapping]] = ..., routing: _Optional[_Union[ReceiverRouting, _Mapping]] = ..., rule_set_version: _Optional[int] = ..., deface: _Optional[_Union[DefaceMode, str]] = ..., join_archived: _Optional[bool] = ..., join_unknown: _Optional[_Union[JoinUnknown, str]] = ..., accept_given_labels: _Optional[bool] = ...) -> None: ...

class ReceiverRouting(_message.Message):
    __slots__ = ("routes", "quarantine_unmatched")
    ROUTES_FIELD_NUMBER: _ClassVar[int]
    QUARANTINE_UNMATCHED_FIELD_NUMBER: _ClassVar[int]
    routes: _containers.RepeatedCompositeFieldContainer[Route]
    quarantine_unmatched: bool
    def __init__(self, routes: _Optional[_Iterable[_Union[Route, _Mapping]]] = ..., quarantine_unmatched: _Optional[bool] = ...) -> None: ...

class Route(_message.Message):
    __slots__ = ("name", "conditions", "storage", "profile", "forward_to", "deface")
    NAME_FIELD_NUMBER: _ClassVar[int]
    CONDITIONS_FIELD_NUMBER: _ClassVar[int]
    STORAGE_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    FORWARD_TO_FIELD_NUMBER: _ClassVar[int]
    DEFACE_FIELD_NUMBER: _ClassVar[int]
    name: str
    conditions: _containers.RepeatedCompositeFieldContainer[_profile_pb2.ProfileCondition]
    storage: str
    profile: ProfileVersionRef
    forward_to: RouteForwardTo
    deface: DefaceMode
    def __init__(self, name: _Optional[str] = ..., conditions: _Optional[_Iterable[_Union[_profile_pb2.ProfileCondition, _Mapping]]] = ..., storage: _Optional[str] = ..., profile: _Optional[_Union[ProfileVersionRef, _Mapping]] = ..., forward_to: _Optional[_Union[RouteForwardTo, _Mapping]] = ..., deface: _Optional[_Union[DefaceMode, str]] = ...) -> None: ...

class RouteForwardTo(_message.Message):
    __slots__ = ("senders",)
    SENDERS_FIELD_NUMBER: _ClassVar[int]
    senders: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, senders: _Optional[_Iterable[str]] = ...) -> None: ...

class AsReceived(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ProfileVersionRef(_message.Message):
    __slots__ = ("name", "version")
    NAME_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    name: str
    version: int
    def __init__(self, name: _Optional[str] = ..., version: _Optional[int] = ...) -> None: ...

class DimseReceiver(_message.Message):
    __slots__ = ("port", "bind_address", "ae_title", "allowed_callers", "any_caller", "tls", "sop_classes", "transfer_syntaxes", "query_retrieve", "commitment", "worklist", "rejections", "accept_unknown_classes", "accept_unknown_syntaxes")
    PORT_FIELD_NUMBER: _ClassVar[int]
    BIND_ADDRESS_FIELD_NUMBER: _ClassVar[int]
    AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    ALLOWED_CALLERS_FIELD_NUMBER: _ClassVar[int]
    ANY_CALLER_FIELD_NUMBER: _ClassVar[int]
    TLS_FIELD_NUMBER: _ClassVar[int]
    SOP_CLASSES_FIELD_NUMBER: _ClassVar[int]
    TRANSFER_SYNTAXES_FIELD_NUMBER: _ClassVar[int]
    QUERY_RETRIEVE_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_FIELD_NUMBER: _ClassVar[int]
    WORKLIST_FIELD_NUMBER: _ClassVar[int]
    REJECTIONS_FIELD_NUMBER: _ClassVar[int]
    ACCEPT_UNKNOWN_CLASSES_FIELD_NUMBER: _ClassVar[int]
    ACCEPT_UNKNOWN_SYNTAXES_FIELD_NUMBER: _ClassVar[int]
    port: int
    bind_address: str
    ae_title: str
    allowed_callers: AllowedCallers
    any_caller: bool
    tls: ReceiverTls
    sop_classes: _containers.RepeatedScalarFieldContainer[str]
    transfer_syntaxes: _containers.RepeatedScalarFieldContainer[str]
    query_retrieve: QueryRetrieve
    commitment: StorageCommitment
    worklist: ModalityWorklist
    rejections: _rejection_pb2.RejectionPolicy
    accept_unknown_classes: bool
    accept_unknown_syntaxes: bool
    def __init__(self, port: _Optional[int] = ..., bind_address: _Optional[str] = ..., ae_title: _Optional[str] = ..., allowed_callers: _Optional[_Union[AllowedCallers, _Mapping]] = ..., any_caller: _Optional[bool] = ..., tls: _Optional[_Union[ReceiverTls, _Mapping]] = ..., sop_classes: _Optional[_Iterable[str]] = ..., transfer_syntaxes: _Optional[_Iterable[str]] = ..., query_retrieve: _Optional[_Union[QueryRetrieve, _Mapping]] = ..., commitment: _Optional[_Union[StorageCommitment, _Mapping]] = ..., worklist: _Optional[_Union[ModalityWorklist, _Mapping]] = ..., rejections: _Optional[_Union[_rejection_pb2.RejectionPolicy, _Mapping]] = ..., accept_unknown_classes: _Optional[bool] = ..., accept_unknown_syntaxes: _Optional[bool] = ...) -> None: ...

class ModalityWorklist(_message.Message):
    __slots__ = ("find", "mpps", "callers", "require_tls")
    FIND_FIELD_NUMBER: _ClassVar[int]
    MPPS_FIELD_NUMBER: _ClassVar[int]
    CALLERS_FIELD_NUMBER: _ClassVar[int]
    REQUIRE_TLS_FIELD_NUMBER: _ClassVar[int]
    find: bool
    mpps: bool
    callers: _containers.RepeatedCompositeFieldContainer[WorklistCaller]
    require_tls: bool
    def __init__(self, find: _Optional[bool] = ..., mpps: _Optional[bool] = ..., callers: _Optional[_Iterable[_Union[WorklistCaller, _Mapping]]] = ..., require_tls: _Optional[bool] = ...) -> None: ...

class WorklistCaller(_message.Message):
    __slots__ = ("rule", "stations")
    RULE_FIELD_NUMBER: _ClassVar[int]
    STATIONS_FIELD_NUMBER: _ClassVar[int]
    rule: CallerRule
    stations: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, rule: _Optional[_Union[CallerRule, _Mapping]] = ..., stations: _Optional[_Iterable[str]] = ...) -> None: ...

class StorageCommitment(_message.Message):
    __slots__ = ("callers", "require_tls", "destinations", "wait", "protected")
    CALLERS_FIELD_NUMBER: _ClassVar[int]
    REQUIRE_TLS_FIELD_NUMBER: _ClassVar[int]
    DESTINATIONS_FIELD_NUMBER: _ClassVar[int]
    WAIT_FIELD_NUMBER: _ClassVar[int]
    PROTECTED_FIELD_NUMBER: _ClassVar[int]
    callers: _containers.RepeatedCompositeFieldContainer[CallerRule]
    require_tls: bool
    destinations: _containers.RepeatedScalarFieldContainer[str]
    wait: _duration_pb2.Duration
    protected: bool
    def __init__(self, callers: _Optional[_Iterable[_Union[CallerRule, _Mapping]]] = ..., require_tls: _Optional[bool] = ..., destinations: _Optional[_Iterable[str]] = ..., wait: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., protected: _Optional[bool] = ...) -> None: ...

class QueryRetrieve(_message.Message):
    __slots__ = ("find", "move", "get", "patient_root", "study_root", "callers", "destinations", "allow_identified", "require_tls", "transcode", "move_as_called")
    FIND_FIELD_NUMBER: _ClassVar[int]
    MOVE_FIELD_NUMBER: _ClassVar[int]
    GET_FIELD_NUMBER: _ClassVar[int]
    PATIENT_ROOT_FIELD_NUMBER: _ClassVar[int]
    STUDY_ROOT_FIELD_NUMBER: _ClassVar[int]
    CALLERS_FIELD_NUMBER: _ClassVar[int]
    DESTINATIONS_FIELD_NUMBER: _ClassVar[int]
    ALLOW_IDENTIFIED_FIELD_NUMBER: _ClassVar[int]
    REQUIRE_TLS_FIELD_NUMBER: _ClassVar[int]
    TRANSCODE_FIELD_NUMBER: _ClassVar[int]
    MOVE_AS_CALLED_FIELD_NUMBER: _ClassVar[int]
    find: bool
    move: bool
    get: bool
    patient_root: bool
    study_root: bool
    callers: _containers.RepeatedCompositeFieldContainer[CallerRule]
    destinations: _containers.RepeatedScalarFieldContainer[str]
    allow_identified: bool
    require_tls: bool
    transcode: _sender_pb2.Transcode
    move_as_called: bool
    def __init__(self, find: _Optional[bool] = ..., move: _Optional[bool] = ..., get: _Optional[bool] = ..., patient_root: _Optional[bool] = ..., study_root: _Optional[bool] = ..., callers: _Optional[_Iterable[_Union[CallerRule, _Mapping]]] = ..., destinations: _Optional[_Iterable[str]] = ..., allow_identified: _Optional[bool] = ..., require_tls: _Optional[bool] = ..., transcode: _Optional[_Union[_sender_pb2.Transcode, str]] = ..., move_as_called: _Optional[bool] = ...) -> None: ...

class StowReceiver(_message.Message):
    __slots__ = ("key_ids", "max_request_bytes", "rejections")
    KEY_IDS_FIELD_NUMBER: _ClassVar[int]
    MAX_REQUEST_BYTES_FIELD_NUMBER: _ClassVar[int]
    REJECTIONS_FIELD_NUMBER: _ClassVar[int]
    key_ids: _containers.RepeatedScalarFieldContainer[str]
    max_request_bytes: int
    rejections: _rejection_pb2.RejectionPolicy
    def __init__(self, key_ids: _Optional[_Iterable[str]] = ..., max_request_bytes: _Optional[int] = ..., rejections: _Optional[_Union[_rejection_pb2.RejectionPolicy, _Mapping]] = ...) -> None: ...

class ImportReceiver(_message.Message):
    __slots__ = ("root", "layout", "path_pattern", "unit_depth", "map_file", "map_key_columns", "map_value_column", "map_key_parts", "map_gives")
    ROOT_FIELD_NUMBER: _ClassVar[int]
    LAYOUT_FIELD_NUMBER: _ClassVar[int]
    PATH_PATTERN_FIELD_NUMBER: _ClassVar[int]
    UNIT_DEPTH_FIELD_NUMBER: _ClassVar[int]
    MAP_FILE_FIELD_NUMBER: _ClassVar[int]
    MAP_KEY_COLUMNS_FIELD_NUMBER: _ClassVar[int]
    MAP_VALUE_COLUMN_FIELD_NUMBER: _ClassVar[int]
    MAP_KEY_PARTS_FIELD_NUMBER: _ClassVar[int]
    MAP_GIVES_FIELD_NUMBER: _ClassVar[int]
    root: str
    layout: ImportLayout
    path_pattern: str
    unit_depth: int
    map_file: str
    map_key_columns: _containers.RepeatedScalarFieldContainer[str]
    map_value_column: str
    map_key_parts: _containers.RepeatedScalarFieldContainer[str]
    map_gives: str
    def __init__(self, root: _Optional[str] = ..., layout: _Optional[_Union[ImportLayout, str]] = ..., path_pattern: _Optional[str] = ..., unit_depth: _Optional[int] = ..., map_file: _Optional[str] = ..., map_key_columns: _Optional[_Iterable[str]] = ..., map_value_column: _Optional[str] = ..., map_key_parts: _Optional[_Iterable[str]] = ..., map_gives: _Optional[str] = ...) -> None: ...

class AllowedCallers(_message.Message):
    __slots__ = ("rules",)
    RULES_FIELD_NUMBER: _ClassVar[int]
    rules: _containers.RepeatedCompositeFieldContainer[CallerRule]
    def __init__(self, rules: _Optional[_Iterable[_Union[CallerRule, _Mapping]]] = ...) -> None: ...

class CallerRule(_message.Message):
    __slots__ = ("calling_ae_title", "address_range", "certificate_sha256", "move_destinations", "max_associations")
    CALLING_AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    ADDRESS_RANGE_FIELD_NUMBER: _ClassVar[int]
    CERTIFICATE_SHA256_FIELD_NUMBER: _ClassVar[int]
    MOVE_DESTINATIONS_FIELD_NUMBER: _ClassVar[int]
    MAX_ASSOCIATIONS_FIELD_NUMBER: _ClassVar[int]
    calling_ae_title: str
    address_range: str
    certificate_sha256: str
    move_destinations: CallerDestinations
    max_associations: int
    def __init__(self, calling_ae_title: _Optional[str] = ..., address_range: _Optional[str] = ..., certificate_sha256: _Optional[str] = ..., move_destinations: _Optional[_Union[CallerDestinations, _Mapping]] = ..., max_associations: _Optional[int] = ...) -> None: ...

class CallerDestinations(_message.Message):
    __slots__ = ("senders",)
    SENDERS_FIELD_NUMBER: _ClassVar[int]
    senders: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, senders: _Optional[_Iterable[str]] = ...) -> None: ...

class ReceiverTls(_message.Message):
    __slots__ = ("certificate_file", "private_key_file", "client_ca_file")
    CERTIFICATE_FILE_FIELD_NUMBER: _ClassVar[int]
    PRIVATE_KEY_FILE_FIELD_NUMBER: _ClassVar[int]
    CLIENT_CA_FILE_FIELD_NUMBER: _ClassVar[int]
    certificate_file: str
    private_key_file: str
    client_ca_file: str
    def __init__(self, certificate_file: _Optional[str] = ..., private_key_file: _Optional[str] = ..., client_ca_file: _Optional[str] = ...) -> None: ...

class NamingRule(_message.Message):
    __slots__ = ("patient", "study", "series", "extractors", "preset")
    PATIENT_FIELD_NUMBER: _ClassVar[int]
    STUDY_FIELD_NUMBER: _ClassVar[int]
    SERIES_FIELD_NUMBER: _ClassVar[int]
    EXTRACTORS_FIELD_NUMBER: _ClassVar[int]
    PRESET_FIELD_NUMBER: _ClassVar[int]
    patient: str
    study: str
    series: str
    extractors: _containers.RepeatedCompositeFieldContainer[NamingExtractor]
    preset: str
    def __init__(self, patient: _Optional[str] = ..., study: _Optional[str] = ..., series: _Optional[str] = ..., extractors: _Optional[_Iterable[_Union[NamingExtractor, _Mapping]]] = ..., preset: _Optional[str] = ...) -> None: ...

class NamingExtractor(_message.Message):
    __slots__ = ("attribute", "pattern", "optional")
    ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    PATTERN_FIELD_NUMBER: _ClassVar[int]
    OPTIONAL_FIELD_NUMBER: _ClassVar[int]
    attribute: str
    pattern: str
    optional: bool
    def __init__(self, attribute: _Optional[str] = ..., pattern: _Optional[str] = ..., optional: _Optional[bool] = ...) -> None: ...

class NamingPreset(_message.Message):
    __slots__ = ("name", "description", "rule")
    NAME_FIELD_NUMBER: _ClassVar[int]
    DESCRIPTION_FIELD_NUMBER: _ClassVar[int]
    RULE_FIELD_NUMBER: _ClassVar[int]
    name: str
    description: str
    rule: NamingRule
    def __init__(self, name: _Optional[str] = ..., description: _Optional[str] = ..., rule: _Optional[_Union[NamingRule, _Mapping]] = ...) -> None: ...

class ListNamingPresetsRequest(_message.Message):
    __slots__ = ("tenant",)
    TENANT_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    def __init__(self, tenant: _Optional[str] = ...) -> None: ...

class ListNamingPresetsResponse(_message.Message):
    __slots__ = ("presets",)
    PRESETS_FIELD_NUMBER: _ClassVar[int]
    presets: _containers.RepeatedCompositeFieldContainer[NamingPreset]
    def __init__(self, presets: _Optional[_Iterable[_Union[NamingPreset, _Mapping]]] = ...) -> None: ...

class TestNamingRequest(_message.Message):
    __slots__ = ("tenant", "receiver", "naming", "samples", "show_values", "allow_identifying_labels")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    NAMING_FIELD_NUMBER: _ClassVar[int]
    SAMPLES_FIELD_NUMBER: _ClassVar[int]
    SHOW_VALUES_FIELD_NUMBER: _ClassVar[int]
    ALLOW_IDENTIFYING_LABELS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    receiver: str
    naming: NamingRule
    samples: _containers.RepeatedCompositeFieldContainer[NamingSample]
    show_values: bool
    allow_identifying_labels: bool
    def __init__(self, tenant: _Optional[str] = ..., receiver: _Optional[str] = ..., naming: _Optional[_Union[NamingRule, _Mapping]] = ..., samples: _Optional[_Iterable[_Union[NamingSample, _Mapping]]] = ..., show_values: _Optional[bool] = ..., allow_identifying_labels: _Optional[bool] = ...) -> None: ...

class NamingSample(_message.Message):
    __slots__ = ("values",)
    class ValuesEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    VALUES_FIELD_NUMBER: _ClassVar[int]
    values: _containers.ScalarMap[str, str]
    def __init__(self, values: _Optional[_Mapping[str, str]] = ...) -> None: ...

class TestNamingResponse(_message.Message):
    __slots__ = ("results",)
    RESULTS_FIELD_NUMBER: _ClassVar[int]
    results: _containers.RepeatedCompositeFieldContainer[NamingResult]
    def __init__(self, results: _Optional[_Iterable[_Union[NamingResult, _Mapping]]] = ...) -> None: ...

class NamingResult(_message.Message):
    __slots__ = ("patient_label", "study_label", "series_label", "fault_label", "fault_attribute", "fault", "parts")
    class PartsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    SERIES_LABEL_FIELD_NUMBER: _ClassVar[int]
    FAULT_LABEL_FIELD_NUMBER: _ClassVar[int]
    FAULT_ATTRIBUTE_FIELD_NUMBER: _ClassVar[int]
    FAULT_FIELD_NUMBER: _ClassVar[int]
    PARTS_FIELD_NUMBER: _ClassVar[int]
    patient_label: str
    study_label: str
    series_label: str
    fault_label: str
    fault_attribute: str
    fault: str
    parts: _containers.ScalarMap[str, str]
    def __init__(self, patient_label: _Optional[str] = ..., study_label: _Optional[str] = ..., series_label: _Optional[str] = ..., fault_label: _Optional[str] = ..., fault_attribute: _Optional[str] = ..., fault: _Optional[str] = ..., parts: _Optional[_Mapping[str, str]] = ...) -> None: ...

class NamingFault(_message.Message):
    __slots__ = ("field", "index", "offset", "fault", "fix")
    FIELD_FIELD_NUMBER: _ClassVar[int]
    INDEX_FIELD_NUMBER: _ClassVar[int]
    OFFSET_FIELD_NUMBER: _ClassVar[int]
    FAULT_FIELD_NUMBER: _ClassVar[int]
    FIX_FIELD_NUMBER: _ClassVar[int]
    field: str
    index: int
    offset: int
    fault: str
    fix: str
    def __init__(self, field: _Optional[str] = ..., index: _Optional[int] = ..., offset: _Optional[int] = ..., fault: _Optional[str] = ..., fix: _Optional[str] = ...) -> None: ...

class RefusedCaller(_message.Message):
    __slots__ = ("calling_ae_title", "address", "count", "last_time", "total", "service")
    CALLING_AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    COUNT_FIELD_NUMBER: _ClassVar[int]
    LAST_TIME_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    SERVICE_FIELD_NUMBER: _ClassVar[int]
    calling_ae_title: str
    address: str
    count: int
    last_time: _timestamp_pb2.Timestamp
    total: int
    service: str
    def __init__(self, calling_ae_title: _Optional[str] = ..., address: _Optional[str] = ..., count: _Optional[int] = ..., last_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., total: _Optional[int] = ..., service: _Optional[str] = ...) -> None: ...

class ReceiverHealth(_message.Message):
    __slots__ = ("state", "down_reason", "detail", "since")
    STATE_FIELD_NUMBER: _ClassVar[int]
    DOWN_REASON_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    SINCE_FIELD_NUMBER: _ClassVar[int]
    state: ReceiverState
    down_reason: ReceiverDownReason
    detail: str
    since: _timestamp_pb2.Timestamp
    def __init__(self, state: _Optional[_Union[ReceiverState, str]] = ..., down_reason: _Optional[_Union[ReceiverDownReason, str]] = ..., detail: _Optional[str] = ..., since: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class CreateReceiverRequest(_message.Message):
    __slots__ = ("tenant", "receiver", "validate_only", "idempotency_key", "allow_identifying_labels")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    ALLOW_IDENTIFYING_LABELS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    receiver: Receiver
    validate_only: bool
    idempotency_key: str
    allow_identifying_labels: bool
    def __init__(self, tenant: _Optional[str] = ..., receiver: _Optional[_Union[Receiver, _Mapping]] = ..., validate_only: _Optional[bool] = ..., idempotency_key: _Optional[str] = ..., allow_identifying_labels: _Optional[bool] = ...) -> None: ...

class CreateReceiverResponse(_message.Message):
    __slots__ = ("receiver", "checks")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CHECKS_FIELD_NUMBER: _ClassVar[int]
    receiver: Receiver
    checks: ReceiverChecks
    def __init__(self, receiver: _Optional[_Union[Receiver, _Mapping]] = ..., checks: _Optional[_Union[ReceiverChecks, _Mapping]] = ...) -> None: ...

class ReceiverCheck(_message.Message):
    __slots__ = ("step", "outcome", "detail")
    STEP_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    step: ReceiverCheckStep
    outcome: ReceiverCheckOutcome
    detail: str
    def __init__(self, step: _Optional[_Union[ReceiverCheckStep, str]] = ..., outcome: _Optional[_Union[ReceiverCheckOutcome, str]] = ..., detail: _Optional[str] = ...) -> None: ...

class ReceiverChecks(_message.Message):
    __slots__ = ("passed", "results")
    PASSED_FIELD_NUMBER: _ClassVar[int]
    RESULTS_FIELD_NUMBER: _ClassVar[int]
    passed: bool
    results: _containers.RepeatedCompositeFieldContainer[ReceiverCheck]
    def __init__(self, passed: _Optional[bool] = ..., results: _Optional[_Iterable[_Union[ReceiverCheck, _Mapping]]] = ...) -> None: ...

class GetReceiverRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class GetReceiverResponse(_message.Message):
    __slots__ = ("receiver",)
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    receiver: Receiver
    def __init__(self, receiver: _Optional[_Union[Receiver, _Mapping]] = ...) -> None: ...

class ListReceiversRequest(_message.Message):
    __slots__ = ("tenant", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListReceiversResponse(_message.Message):
    __slots__ = ("receivers", "next_page_token")
    RECEIVERS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    receivers: _containers.RepeatedCompositeFieldContainer[Receiver]
    next_page_token: str
    def __init__(self, receivers: _Optional[_Iterable[_Union[Receiver, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class UpdateReceiverRequest(_message.Message):
    __slots__ = ("tenant", "receiver", "update_mask", "force", "force_reason", "validate_only", "etag", "allow_identifying_labels")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    FORCE_FIELD_NUMBER: _ClassVar[int]
    FORCE_REASON_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    ALLOW_IDENTIFYING_LABELS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    receiver: Receiver
    update_mask: _field_mask_pb2.FieldMask
    force: bool
    force_reason: str
    validate_only: bool
    etag: str
    allow_identifying_labels: bool
    def __init__(self, tenant: _Optional[str] = ..., receiver: _Optional[_Union[Receiver, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ..., force: _Optional[bool] = ..., force_reason: _Optional[str] = ..., validate_only: _Optional[bool] = ..., etag: _Optional[str] = ..., allow_identifying_labels: _Optional[bool] = ...) -> None: ...

class UpdateReceiverResponse(_message.Message):
    __slots__ = ("receiver", "checks")
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    CHECKS_FIELD_NUMBER: _ClassVar[int]
    receiver: Receiver
    checks: ReceiverChecks
    def __init__(self, receiver: _Optional[_Union[Receiver, _Mapping]] = ..., checks: _Optional[_Union[ReceiverChecks, _Mapping]] = ...) -> None: ...

class DeleteReceiverRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class DeleteReceiverResponse(_message.Message):
    __slots__ = ("receiver",)
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    receiver: Receiver
    def __init__(self, receiver: _Optional[_Union[Receiver, _Mapping]] = ...) -> None: ...

class JobReceiver(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class TryReceiverProfileRequest(_message.Message):
    __slots__ = ("tenant", "receiver", "profile", "profile_version")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    PROFILE_VERSION_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    receiver: str
    profile: str
    profile_version: int
    def __init__(self, tenant: _Optional[str] = ..., receiver: _Optional[str] = ..., profile: _Optional[str] = ..., profile_version: _Optional[int] = ...) -> None: ...

class TryReceiverProfileResponse(_message.Message):
    __slots__ = ("profile", "profile_version", "tried", "studies", "files", "changed", "held", "unchanged", "skipped", "elements", "holds")
    PROFILE_FIELD_NUMBER: _ClassVar[int]
    PROFILE_VERSION_FIELD_NUMBER: _ClassVar[int]
    TRIED_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    CHANGED_FIELD_NUMBER: _ClassVar[int]
    HELD_FIELD_NUMBER: _ClassVar[int]
    UNCHANGED_FIELD_NUMBER: _ClassVar[int]
    SKIPPED_FIELD_NUMBER: _ClassVar[int]
    ELEMENTS_FIELD_NUMBER: _ClassVar[int]
    HOLDS_FIELD_NUMBER: _ClassVar[int]
    profile: str
    profile_version: int
    tried: _timestamp_pb2.Timestamp
    studies: int
    files: int
    changed: int
    held: int
    unchanged: int
    skipped: int
    elements: _containers.RepeatedCompositeFieldContainer[ChangeElement]
    holds: _containers.RepeatedCompositeFieldContainer[ChangeHold]
    def __init__(self, profile: _Optional[str] = ..., profile_version: _Optional[int] = ..., tried: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., studies: _Optional[int] = ..., files: _Optional[int] = ..., changed: _Optional[int] = ..., held: _Optional[int] = ..., unchanged: _Optional[int] = ..., skipped: _Optional[int] = ..., elements: _Optional[_Iterable[_Union[ChangeElement, _Mapping]]] = ..., holds: _Optional[_Iterable[_Union[ChangeHold, _Mapping]]] = ...) -> None: ...

class ChangeElement(_message.Message):
    __slots__ = ("tag", "action", "files")
    TAG_FIELD_NUMBER: _ClassVar[int]
    ACTION_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    tag: str
    action: str
    files: int
    def __init__(self, tag: _Optional[str] = ..., action: _Optional[str] = ..., files: _Optional[int] = ...) -> None: ...

class ChangeHold(_message.Message):
    __slots__ = ("reason", "files")
    REASON_FIELD_NUMBER: _ClassVar[int]
    FILES_FIELD_NUMBER: _ClassVar[int]
    reason: str
    files: int
    def __init__(self, reason: _Optional[str] = ..., files: _Optional[int] = ...) -> None: ...
