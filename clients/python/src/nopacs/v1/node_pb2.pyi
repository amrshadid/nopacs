import datetime

from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import field_mask_pb2 as _field_mask_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from nopacs.v1 import job_pb2 as _job_pb2
from nopacs.v1 import sender_pb2 as _sender_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class NodeModel(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    NODE_MODEL_UNSPECIFIED: _ClassVar[NodeModel]
    NODE_MODEL_STUDY_ROOT: _ClassVar[NodeModel]
    NODE_MODEL_PATIENT_ROOT: _ClassVar[NodeModel]

class Weekday(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    WEEKDAY_UNSPECIFIED: _ClassVar[Weekday]
    WEEKDAY_MONDAY: _ClassVar[Weekday]
    WEEKDAY_TUESDAY: _ClassVar[Weekday]
    WEEKDAY_WEDNESDAY: _ClassVar[Weekday]
    WEEKDAY_THURSDAY: _ClassVar[Weekday]
    WEEKDAY_FRIDAY: _ClassVar[Weekday]
    WEEKDAY_SATURDAY: _ClassVar[Weekday]
    WEEKDAY_SUNDAY: _ClassVar[Weekday]

class NodeTestStep(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    NODE_TEST_STEP_UNSPECIFIED: _ClassVar[NodeTestStep]
    NODE_TEST_STEP_ECHO: _ClassVar[NodeTestStep]
    NODE_TEST_STEP_FIND: _ClassVar[NodeTestStep]

class NodeTestOutcome(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    NODE_TEST_OUTCOME_UNSPECIFIED: _ClassVar[NodeTestOutcome]
    NODE_TEST_OUTCOME_PASSED: _ClassVar[NodeTestOutcome]
    NODE_TEST_OUTCOME_FAILED: _ClassVar[NodeTestOutcome]
    NODE_TEST_OUTCOME_SKIPPED: _ClassVar[NodeTestOutcome]

class QueryLevel(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    QUERY_LEVEL_UNSPECIFIED: _ClassVar[QueryLevel]
    QUERY_LEVEL_STUDY: _ClassVar[QueryLevel]
    QUERY_LEVEL_SERIES: _ClassVar[QueryLevel]
    QUERY_LEVEL_IMAGE: _ClassVar[QueryLevel]
NODE_MODEL_UNSPECIFIED: NodeModel
NODE_MODEL_STUDY_ROOT: NodeModel
NODE_MODEL_PATIENT_ROOT: NodeModel
WEEKDAY_UNSPECIFIED: Weekday
WEEKDAY_MONDAY: Weekday
WEEKDAY_TUESDAY: Weekday
WEEKDAY_WEDNESDAY: Weekday
WEEKDAY_THURSDAY: Weekday
WEEKDAY_FRIDAY: Weekday
WEEKDAY_SATURDAY: Weekday
WEEKDAY_SUNDAY: Weekday
NODE_TEST_STEP_UNSPECIFIED: NodeTestStep
NODE_TEST_STEP_ECHO: NodeTestStep
NODE_TEST_STEP_FIND: NodeTestStep
NODE_TEST_OUTCOME_UNSPECIFIED: NodeTestOutcome
NODE_TEST_OUTCOME_PASSED: NodeTestOutcome
NODE_TEST_OUTCOME_FAILED: NodeTestOutcome
NODE_TEST_OUTCOME_SKIPPED: NodeTestOutcome
QUERY_LEVEL_UNSPECIFIED: QueryLevel
QUERY_LEVEL_STUDY: QueryLevel
QUERY_LEVEL_SERIES: QueryLevel
QUERY_LEVEL_IMAGE: QueryLevel

class Node(_message.Message):
    __slots__ = ("name", "dimse", "dicomweb", "receiver", "max_associations", "connect_timeout", "response_timeout", "create_time", "update_time", "etag", "allow_identified", "pull_windows", "pull_time_zone", "max_bytes_per_second", "max_studies_per_hour")
    NAME_FIELD_NUMBER: _ClassVar[int]
    DIMSE_FIELD_NUMBER: _ClassVar[int]
    DICOMWEB_FIELD_NUMBER: _ClassVar[int]
    RECEIVER_FIELD_NUMBER: _ClassVar[int]
    MAX_ASSOCIATIONS_FIELD_NUMBER: _ClassVar[int]
    CONNECT_TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    RESPONSE_TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    UPDATE_TIME_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    ALLOW_IDENTIFIED_FIELD_NUMBER: _ClassVar[int]
    PULL_WINDOWS_FIELD_NUMBER: _ClassVar[int]
    PULL_TIME_ZONE_FIELD_NUMBER: _ClassVar[int]
    MAX_BYTES_PER_SECOND_FIELD_NUMBER: _ClassVar[int]
    MAX_STUDIES_PER_HOUR_FIELD_NUMBER: _ClassVar[int]
    name: str
    dimse: DimseNode
    dicomweb: DicomwebNode
    receiver: str
    max_associations: int
    connect_timeout: _duration_pb2.Duration
    response_timeout: _duration_pb2.Duration
    create_time: _timestamp_pb2.Timestamp
    update_time: _timestamp_pb2.Timestamp
    etag: str
    allow_identified: bool
    pull_windows: _containers.RepeatedCompositeFieldContainer[PullWindow]
    pull_time_zone: str
    max_bytes_per_second: int
    max_studies_per_hour: int
    def __init__(self, name: _Optional[str] = ..., dimse: _Optional[_Union[DimseNode, _Mapping]] = ..., dicomweb: _Optional[_Union[DicomwebNode, _Mapping]] = ..., receiver: _Optional[str] = ..., max_associations: _Optional[int] = ..., connect_timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., response_timeout: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., update_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., etag: _Optional[str] = ..., allow_identified: _Optional[bool] = ..., pull_windows: _Optional[_Iterable[_Union[PullWindow, _Mapping]]] = ..., pull_time_zone: _Optional[str] = ..., max_bytes_per_second: _Optional[int] = ..., max_studies_per_hour: _Optional[int] = ...) -> None: ...

class PullWindow(_message.Message):
    __slots__ = ("days", "start", "end")
    DAYS_FIELD_NUMBER: _ClassVar[int]
    START_FIELD_NUMBER: _ClassVar[int]
    END_FIELD_NUMBER: _ClassVar[int]
    days: _containers.RepeatedScalarFieldContainer[Weekday]
    start: str
    end: str
    def __init__(self, days: _Optional[_Iterable[_Union[Weekday, str]]] = ..., start: _Optional[str] = ..., end: _Optional[str] = ...) -> None: ...

class DimseNode(_message.Message):
    __slots__ = ("host", "port", "called_ae_title", "calling_ae_title", "tls", "model", "method", "store_ae_title")
    HOST_FIELD_NUMBER: _ClassVar[int]
    PORT_FIELD_NUMBER: _ClassVar[int]
    CALLED_AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    CALLING_AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    TLS_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    METHOD_FIELD_NUMBER: _ClassVar[int]
    STORE_AE_TITLE_FIELD_NUMBER: _ClassVar[int]
    host: str
    port: int
    called_ae_title: str
    calling_ae_title: str
    tls: _sender_pb2.SenderTls
    model: NodeModel
    method: _job_pb2.NodeRetrieveMethod
    store_ae_title: str
    def __init__(self, host: _Optional[str] = ..., port: _Optional[int] = ..., called_ae_title: _Optional[str] = ..., calling_ae_title: _Optional[str] = ..., tls: _Optional[_Union[_sender_pb2.SenderTls, _Mapping]] = ..., model: _Optional[_Union[NodeModel, str]] = ..., method: _Optional[_Union[_job_pb2.NodeRetrieveMethod, str]] = ..., store_ae_title: _Optional[str] = ...) -> None: ...

class DicomwebNode(_message.Message):
    __slots__ = ("url", "authentication", "username", "header_name", "credential", "credential_set", "tls", "url_withheld")
    URL_FIELD_NUMBER: _ClassVar[int]
    AUTHENTICATION_FIELD_NUMBER: _ClassVar[int]
    USERNAME_FIELD_NUMBER: _ClassVar[int]
    HEADER_NAME_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_FIELD_NUMBER: _ClassVar[int]
    CREDENTIAL_SET_FIELD_NUMBER: _ClassVar[int]
    TLS_FIELD_NUMBER: _ClassVar[int]
    URL_WITHHELD_FIELD_NUMBER: _ClassVar[int]
    url: str
    authentication: _sender_pb2.StowAuthentication
    username: str
    header_name: str
    credential: str
    credential_set: bool
    tls: _sender_pb2.SenderTls
    url_withheld: bool
    def __init__(self, url: _Optional[str] = ..., authentication: _Optional[_Union[_sender_pb2.StowAuthentication, str]] = ..., username: _Optional[str] = ..., header_name: _Optional[str] = ..., credential: _Optional[str] = ..., credential_set: _Optional[bool] = ..., tls: _Optional[_Union[_sender_pb2.SenderTls, _Mapping]] = ..., url_withheld: _Optional[bool] = ...) -> None: ...

class CreateNodeRequest(_message.Message):
    __slots__ = ("tenant", "node", "validate_only", "idempotency_key")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NODE_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    node: Node
    validate_only: bool
    idempotency_key: str
    def __init__(self, tenant: _Optional[str] = ..., node: _Optional[_Union[Node, _Mapping]] = ..., validate_only: _Optional[bool] = ..., idempotency_key: _Optional[str] = ...) -> None: ...

class CreateNodeResponse(_message.Message):
    __slots__ = ("node", "warnings", "test")
    NODE_FIELD_NUMBER: _ClassVar[int]
    WARNINGS_FIELD_NUMBER: _ClassVar[int]
    TEST_FIELD_NUMBER: _ClassVar[int]
    node: Node
    warnings: _containers.RepeatedScalarFieldContainer[str]
    test: NodeTest
    def __init__(self, node: _Optional[_Union[Node, _Mapping]] = ..., warnings: _Optional[_Iterable[str]] = ..., test: _Optional[_Union[NodeTest, _Mapping]] = ...) -> None: ...

class NodeTestResult(_message.Message):
    __slots__ = ("step", "outcome", "phrase", "elapsed")
    STEP_FIELD_NUMBER: _ClassVar[int]
    OUTCOME_FIELD_NUMBER: _ClassVar[int]
    PHRASE_FIELD_NUMBER: _ClassVar[int]
    ELAPSED_FIELD_NUMBER: _ClassVar[int]
    step: NodeTestStep
    outcome: NodeTestOutcome
    phrase: str
    elapsed: _duration_pb2.Duration
    def __init__(self, step: _Optional[_Union[NodeTestStep, str]] = ..., outcome: _Optional[_Union[NodeTestOutcome, str]] = ..., phrase: _Optional[str] = ..., elapsed: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class NodeTest(_message.Message):
    __slots__ = ("passed", "results", "unreachable", "destination_refused")
    PASSED_FIELD_NUMBER: _ClassVar[int]
    RESULTS_FIELD_NUMBER: _ClassVar[int]
    UNREACHABLE_FIELD_NUMBER: _ClassVar[int]
    DESTINATION_REFUSED_FIELD_NUMBER: _ClassVar[int]
    passed: bool
    results: _containers.RepeatedCompositeFieldContainer[NodeTestResult]
    unreachable: bool
    destination_refused: bool
    def __init__(self, passed: _Optional[bool] = ..., results: _Optional[_Iterable[_Union[NodeTestResult, _Mapping]]] = ..., unreachable: _Optional[bool] = ..., destination_refused: _Optional[bool] = ...) -> None: ...

class GetNodeRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class GetNodeResponse(_message.Message):
    __slots__ = ("node",)
    NODE_FIELD_NUMBER: _ClassVar[int]
    node: Node
    def __init__(self, node: _Optional[_Union[Node, _Mapping]] = ...) -> None: ...

class ListNodesRequest(_message.Message):
    __slots__ = ("tenant", "page_size", "page_token")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    page_size: int
    page_token: str
    def __init__(self, tenant: _Optional[str] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListNodesResponse(_message.Message):
    __slots__ = ("nodes", "next_page_token")
    NODES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    nodes: _containers.RepeatedCompositeFieldContainer[Node]
    next_page_token: str
    def __init__(self, nodes: _Optional[_Iterable[_Union[Node, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...

class UpdateNodeRequest(_message.Message):
    __slots__ = ("tenant", "node", "update_mask", "validate_only", "etag")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NODE_FIELD_NUMBER: _ClassVar[int]
    UPDATE_MASK_FIELD_NUMBER: _ClassVar[int]
    VALIDATE_ONLY_FIELD_NUMBER: _ClassVar[int]
    ETAG_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    node: Node
    update_mask: _field_mask_pb2.FieldMask
    validate_only: bool
    etag: str
    def __init__(self, tenant: _Optional[str] = ..., node: _Optional[_Union[Node, _Mapping]] = ..., update_mask: _Optional[_Union[_field_mask_pb2.FieldMask, _Mapping]] = ..., validate_only: _Optional[bool] = ..., etag: _Optional[str] = ...) -> None: ...

class UpdateNodeResponse(_message.Message):
    __slots__ = ("node", "warnings", "test")
    NODE_FIELD_NUMBER: _ClassVar[int]
    WARNINGS_FIELD_NUMBER: _ClassVar[int]
    TEST_FIELD_NUMBER: _ClassVar[int]
    node: Node
    warnings: _containers.RepeatedScalarFieldContainer[str]
    test: NodeTest
    def __init__(self, node: _Optional[_Union[Node, _Mapping]] = ..., warnings: _Optional[_Iterable[str]] = ..., test: _Optional[_Union[NodeTest, _Mapping]] = ...) -> None: ...

class DeleteNodeRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class DeleteNodeResponse(_message.Message):
    __slots__ = ("node",)
    NODE_FIELD_NUMBER: _ClassVar[int]
    node: Node
    def __init__(self, node: _Optional[_Union[Node, _Mapping]] = ...) -> None: ...

class EchoNodeRequest(_message.Message):
    __slots__ = ("tenant", "name")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    name: str
    def __init__(self, tenant: _Optional[str] = ..., name: _Optional[str] = ...) -> None: ...

class EchoNodeResponse(_message.Message):
    __slots__ = ("answered", "phrase", "elapsed", "unreachable")
    ANSWERED_FIELD_NUMBER: _ClassVar[int]
    PHRASE_FIELD_NUMBER: _ClassVar[int]
    ELAPSED_FIELD_NUMBER: _ClassVar[int]
    UNREACHABLE_FIELD_NUMBER: _ClassVar[int]
    answered: bool
    phrase: str
    elapsed: _duration_pb2.Duration
    unreachable: bool
    def __init__(self, answered: _Optional[bool] = ..., phrase: _Optional[str] = ..., elapsed: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., unreachable: _Optional[bool] = ...) -> None: ...

class QueryRequest(_message.Message):
    __slots__ = ("tenant", "node", "condition", "level", "fields", "limit")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NODE_FIELD_NUMBER: _ClassVar[int]
    CONDITION_FIELD_NUMBER: _ClassVar[int]
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    FIELDS_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    node: str
    condition: str
    level: QueryLevel
    fields: _containers.RepeatedScalarFieldContainer[str]
    limit: int
    def __init__(self, tenant: _Optional[str] = ..., node: _Optional[str] = ..., condition: _Optional[str] = ..., level: _Optional[_Union[QueryLevel, str]] = ..., fields: _Optional[_Iterable[str]] = ..., limit: _Optional[int] = ...) -> None: ...

class QueryAttribute(_message.Message):
    __slots__ = ("tag", "keyword", "value")
    TAG_FIELD_NUMBER: _ClassVar[int]
    KEYWORD_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    tag: str
    keyword: str
    value: str
    def __init__(self, tag: _Optional[str] = ..., keyword: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...

class QueryMatch(_message.Message):
    __slots__ = ("attributes",)
    ATTRIBUTES_FIELD_NUMBER: _ClassVar[int]
    attributes: _containers.RepeatedCompositeFieldContainer[QueryAttribute]
    def __init__(self, attributes: _Optional[_Iterable[_Union[QueryAttribute, _Mapping]]] = ...) -> None: ...

class QueryResponse(_message.Message):
    __slots__ = ("matches", "last", "total", "truncated", "keys_not_supported")
    MATCHES_FIELD_NUMBER: _ClassVar[int]
    LAST_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_FIELD_NUMBER: _ClassVar[int]
    KEYS_NOT_SUPPORTED_FIELD_NUMBER: _ClassVar[int]
    matches: _containers.RepeatedCompositeFieldContainer[QueryMatch]
    last: bool
    total: int
    truncated: bool
    keys_not_supported: bool
    def __init__(self, matches: _Optional[_Iterable[_Union[QueryMatch, _Mapping]]] = ..., last: _Optional[bool] = ..., total: _Optional[int] = ..., truncated: _Optional[bool] = ..., keys_not_supported: _Optional[bool] = ...) -> None: ...

class RetrieveRequest(_message.Message):
    __slots__ = ("tenant", "node", "study_instance_uids", "condition", "verify_instances", "reason", "idempotency_key", "labels")
    TENANT_FIELD_NUMBER: _ClassVar[int]
    NODE_FIELD_NUMBER: _ClassVar[int]
    STUDY_INSTANCE_UIDS_FIELD_NUMBER: _ClassVar[int]
    CONDITION_FIELD_NUMBER: _ClassVar[int]
    VERIFY_INSTANCES_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_FIELD_NUMBER: _ClassVar[int]
    LABELS_FIELD_NUMBER: _ClassVar[int]
    tenant: str
    node: str
    study_instance_uids: _containers.RepeatedScalarFieldContainer[str]
    condition: str
    verify_instances: bool
    reason: str
    idempotency_key: str
    labels: _containers.RepeatedCompositeFieldContainer[StudyLabels]
    def __init__(self, tenant: _Optional[str] = ..., node: _Optional[str] = ..., study_instance_uids: _Optional[_Iterable[str]] = ..., condition: _Optional[str] = ..., verify_instances: _Optional[bool] = ..., reason: _Optional[str] = ..., idempotency_key: _Optional[str] = ..., labels: _Optional[_Iterable[_Union[StudyLabels, _Mapping]]] = ...) -> None: ...

class StudyLabels(_message.Message):
    __slots__ = ("study_instance_uid", "patient_label", "study_label")
    STUDY_INSTANCE_UID_FIELD_NUMBER: _ClassVar[int]
    PATIENT_LABEL_FIELD_NUMBER: _ClassVar[int]
    STUDY_LABEL_FIELD_NUMBER: _ClassVar[int]
    study_instance_uid: str
    patient_label: str
    study_label: str
    def __init__(self, study_instance_uid: _Optional[str] = ..., patient_label: _Optional[str] = ..., study_label: _Optional[str] = ...) -> None: ...

class RetrieveResponse(_message.Message):
    __slots__ = ("job", "studies", "labeled")
    JOB_FIELD_NUMBER: _ClassVar[int]
    STUDIES_FIELD_NUMBER: _ClassVar[int]
    LABELED_FIELD_NUMBER: _ClassVar[int]
    job: _job_pb2.Job
    studies: int
    labeled: int
    def __init__(self, job: _Optional[_Union[_job_pb2.Job, _Mapping]] = ..., studies: _Optional[int] = ..., labeled: _Optional[int] = ...) -> None: ...
